package nativeios

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/catalog"
	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/nativecomponents"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/store"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

// Driver is owned by the daemon. Inputs are pinned into the task workspace on
// its first run; subsequent retries do not silently consume a changed recipe.
type Driver struct {
	Root, CacheDir, Proxy string
	DownloadOptions       *store.Options
	InstallComponents     func(context.Context, func(store.Progress)) (nativecomponents.Base, error)
	HTTPClient            *http.Client
	CheckSpace            func(string, uint64) error
	Patch                 func(context.Context, iosbuild.FirmwareOptions, func(iosbuild.FirmwareProgress)) error
	Recovery              func(context.Context, daemon.RecoveryOptions, func(context.Context, string) error) error
	Restore               func(context.Context, iosbuild.RestoreOptions, func(iosbuild.RestoreProgress)) error
	OfflineAPFS           OfflineAPFSOpener
	Controller            BootController
}

type imageReceipt struct {
	Directory        bool   `json:"directory,omitempty"`
	Path             string `json:"path"`
	Bytes            int64  `json:"bytes"`
	ObservedSHA256   string `json:"observed_sha256"`
	ChecksumVerified bool   `json:"checksum_verified"`
}

type buildReceipt struct {
	RestoreDirectory string            `json:"restore_directory"`
	Files            map[string]string `json:"files"`
	ImportedSHA256   string            `json:"imported_sha256,omitempty"`
}

func waiting(format string, args ...any) error {
	return fmt.Errorf("%w: %s", provision.ErrWaiting, fmt.Sprintf(format, args...))
}

func (d Driver) RunStep(ctx context.Context, r provision.Record, step string, emit func(uiapi.Step)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.Request.System != "ios" || (r.Request.Engine != "" && r.Request.Engine != uiapi.NativeIOSEngine) {
		return waiting("当前准备驱动只提供原生 iOS")
	}
	if r.Request.Resources.DiskGiB < uiapi.MinDiskGiB || r.Request.Resources.DiskGiB > uiapi.MaxDiskGiB {
		return fmt.Errorf("iOS 磁盘容量须为 %d–%d GiB", uiapi.MinDiskGiB, uiapi.MaxDiskGiB)
	}
	id, err := hex.DecodeString(r.Task.ID)
	if err != nil || len(id) != 16 || !absolute(d.Root) || !absolute(d.CacheDir) {
		return errors.New("invalid native task workspace")
	}
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	if err := os.MkdirAll(work, 0700); err != nil {
		return err
	}
	var inputs Inputs
	if r.Recipe != nil && r.Recipe.ID == provision.TemplateRecipe {
		if !absolute(r.Request.Runtime) || !absolute(r.Request.Path) || !absolute(r.Request.Directory) || r.Request.Model != "iPhone17,3" {
			return errors.New("模板任务的路径或客体机型无效")
		}
		inputs = Inputs{Runtime: r.Request.Runtime, Version: r.Request.Version, Model: r.Request.Model}
		if step != "template.clone" && step != "boot" && step != "setup" {
			return errors.New("模板任务不能执行完整恢复步骤")
		}
	} else {
		if step == "template.clone" {
			return errors.New("完整恢复任务不能切换到模板")
		}
		inputs, err = d.inputs(r, work)
		if err != nil {
			return err
		}
	}
	var previousTime time.Time
	var previousBytes int64
	var previousDetail string
	var rate float64
	progress := func(detail string, n, total int64) {
		if emit != nil {
			update := uiapi.Step{ID: step, Detail: detail, Bytes: n, Total: total}
			now := time.Now()
			if previousDetail != detail || previousTime.IsZero() || n < previousBytes {
				previousTime, previousBytes, rate = now, n, 0
			} else if seconds := now.Sub(previousTime).Seconds(); seconds >= 1 {
				// n 是全部连接的累计有效字节；按整秒采样，避免相邻事件挤在一起制造虚高瞬时速度。
				rate = float64(n-previousBytes) / seconds
				previousTime, previousBytes = now, n
			}
			previousDetail = detail
			update.Rate = rate
			if rate > 0 && total > n {
				seconds := float64(total-n) / rate
				if seconds < float64(math.MaxInt64)/float64(time.Second) {
					update.ETA = time.Duration(seconds * float64(time.Second))
				}
			}
			emit(update)
		}
	}
	switch step {
	case "template.clone":
		progress("校验已停机的压缩模板和私有写层空间", 0, 0)
		return d.cloneTemplate(ctx, r)
	case "engine":
		if err := d.checkSpace(r, inputs); err != nil {
			return err
		}
		if inputs.CatalogID != "" {
			inputs, err = d.installHostComponents(ctx, work, inputs, progress)
			if err != nil {
				return err
			}
			if err := checkEngine(inputs.Runtime); err != nil {
				return err
			}
			progress("原生引擎已找到；按所选版本准备固件下载", 0, 0)
			return nil
		}
		return d.createBundle(ctx, r, inputs)
	case "firmware", "components":
		if inputs.PreparedRestore != "" {
			if step == "components" {
				progress("使用预制恢复树内的系统组件", 0, 0)
				return nil
			}
			if containsPath(inputs.PreparedRestore, work) || containsPath(inputs.PreparedRestore, r.Request.Directory) || containsPath(r.Request.Directory, inputs.PreparedRestore) || containsPath(filepath.Join(d.Root, "preparation"), inputs.PreparedRestore) {
				return errors.New("prepared restore tree must be separate from VM and preparation workspaces")
			}
			for _, component := range []string{inputs.Runtime, inputs.OpenAVB, inputs.OpenSEP, inputs.RestoreHelper} {
				if component != "" && containsPath(inputs.PreparedRestore, component) {
					return errors.New("prepared restore tree must not contain host components or ROM sources")
				}
			}
			receipt, err := d.obtain(ctx, Image{Directory: inputs.PreparedRestore}, "", progress)
			if err != nil {
				return err
			}
			return writeJSON(filepath.Join(work, "prepared.json"), receipt)
		}
		image, name := inputs.IPhone, "iphone"
		if step == "components" {
			image, name = inputs.CloudOS, "cloudos"
		}
		receipt, err := d.obtain(ctx, image, filepath.Join(work, "downloads", name+".ipsw"), progress)
		if err != nil {
			return err
		}
		return writeJSON(filepath.Join(work, name+".json"), receipt)
	case "verify":
		if inputs.PreparedRestore != "" {
			_, err := verifyPrepared(ctx, work, inputs, inputs.PreparedRestore)
			return err
		}
		phone, cloud, err := verifiedImages(ctx, work)
		if err != nil {
			return err
		}
		phoneInfo, err := inspectImage(phone, inputs.Model, "")
		if err != nil {
			return err
		}
		if phoneInfo.Version != inputs.Version {
			return errors.New("iPhone IPSW 版本与所选配方不符")
		}
		cloudInfo, err := inspectImage(cloud, "", "vphone600ap")
		if err != nil {
			return err
		}
		if inputs.CatalogID != "" {
			v, err := catalog.Resolve(r.Request.System, runtime.GOOS, runtime.GOARCH, inputs.Model, inputs.CatalogID)
			if err != nil || phoneInfo.Build != v.Build || cloudInfo.Build != v.PCCBuild {
				return errors.New("固件 build 与所选 iOS / cloudOS 配对不符")
			}
		}
		progress("已验证两份 IPSW 的字节和机型；恢复票据由恢复引擎验证", phone.Bytes+cloud.Bytes, phone.Bytes+cloud.Bytes)
		return nil
	case "firmware.build":
		if inputs.CatalogID != "" {
			inputs, err = d.installHostComponents(ctx, work, inputs, progress)
			if err != nil {
				return err
			}
		}
		if inputs.PreparedRestore != "" {
			return d.adoptPrepared(ctx, r, work, inputs, progress)
		}
		return d.buildFirmware(ctx, r, work, inputs, progress)
	case "restore":
		return d.restore(ctx, r, work, inputs, progress)
	case "install":
		return d.install(ctx, r, work, inputs, progress)
	case "boot":
		return d.boot(ctx, r, work, inputs, progress)
	case "setup":
		return d.setup(ctx, r, work, inputs, progress)
	default:
		return fmt.Errorf("unknown native iOS step %q", step)
	}
}

func (d Driver) inputs(r provision.Record, work string) (Inputs, error) {
	var p Inputs
	requestedScale := r.Request.Resources.DisplayScale
	if requestedScale < 0 || requestedScale > 3 {
		return p, errors.New("native display scale must be 1, 2 or 3")
	}
	pin := filepath.Join(work, "inputs.json")
	err := readJSON(pin, &p)
	if errors.Is(err, os.ErrNotExist) {
		path := r.Request.Path
		if path == "" {
			path = filepath.Join(d.Root, "engines", "sinapis-ios", "provision.json")
		}
		if !absolute(path) {
			return p, errors.New("native preparation inputs path must be absolute")
		}
		if err = readJSON(path, &p); errors.Is(err, os.ErrNotExist) {
			if r.Request.Path != "" {
				return p, waiting("找不到指定的原生准备清单：%s", path)
			}
			p, err = d.catalogInputs(r)
		}
		if err != nil {
			return p, err
		}
		if p.Scale == 0 {
			p.Scale = 1
		}
		if p.DisplayHz == 0 {
			p.DisplayHz = engine.DefaultDisplayHz
		}
		// 明确的创建选项只在首次固定输入时覆盖清单；重试需与已固定倍率一致。
		if requestedScale != 0 {
			p.Scale = requestedScale
		}
		if err = p.validate(); err != nil {
			return p, err
		}
		if !matchesSelection(p, r) {
			return p, errors.New("native preparation inputs do not match the selected model/version")
		}
		if err = writeJSON(pin, p); err != nil {
			return p, err
		}
	} else if err != nil {
		return p, err
	}
	if err = p.validate(); err != nil {
		return p, err
	}
	if !matchesSelection(p, r) {
		return p, errors.New("pinned native inputs do not match this task")
	}
	if requestedScale != 0 && p.Scale != requestedScale {
		return p, errors.New("pinned native display scale does not match this task")
	}
	return p, nil
}

func (d Driver) createBundle(ctx context.Context, r provision.Record, p Inputs) error {
	if _, err := engine.ReadManifest(p.Runtime); err != nil {
		return fmt.Errorf("原生引擎清单：%w", err)
	}
	components := []string{engine.NativeExecutable(p.Runtime), p.OpenAVB, p.OpenSEP}
	if p.PreparedRestore == "" {
		components = append(components, p.FirmwareHelper)
	}
	for _, path := range components {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return waiting("已保留固件下载；当前引擎包缺少完整准备组件：%s。请安装含完整固件生成工具与启动 ROM 的原生组件包后继续。", path)
		}
	}
	cid := r.Request.GuestCID
	if cid == 0 {
		cid = 3
	}
	options := iosbuild.BundleOptions{TaskID: r.Task.ID, Directory: r.Request.Directory, Model: p.Model, CPUs: r.Request.Resources.CPUs, MemoryGiB: r.Request.Resources.MemoryGiB, DiskGiB: r.Request.Resources.DiskGiB, Scale: p.Scale, DisplayHz: p.DisplayHz, CID: cid, OpenAVB: p.OpenAVB, OpenSEP: p.OpenSEP}
	if _, err := os.Lstat(options.Directory); errors.Is(err, os.ErrNotExist) {
		_, err = iosbuild.CreateBundle(ctx, options)
		return err
	}
	var bundle iosbuild.Bundle
	if err := readJSON(filepath.Join(options.Directory, "sinapis-bundle.json"), &bundle); err != nil {
		return fmt.Errorf("已有 VM 目录不能归属于此准备任务：%w", err)
	}
	if bundle.TaskID != r.Task.ID || bundle.Directory != options.Directory || bundle.Model != p.Model || bundle.CPUs != options.CPUs || bundle.MemoryGiB != options.MemoryGiB || bundle.DiskGiB != options.DiskGiB || bundle.CID != cid || bundle.Scale != p.Scale || bundle.DisplayHz != p.DisplayHz || bundle.ECID == 0 {
		return errors.New("已有 VM 属于其他任务或资源配置不符，未覆盖")
	}
	ecid, err := os.ReadFile(filepath.Join(options.Directory, "ecid"))
	if err != nil {
		return err
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(ecid)), 0, 64)
	if err != nil || n != bundle.ECID {
		return errors.New("准备任务 ECID 不符")
	}
	for name, source := range map[string]string{"OpenAVB.bin": p.OpenAVB, "OpenSEP.bin": p.OpenSEP} {
		_, want, err := digestFile(ctx, source)
		if err != nil {
			return err
		}
		_, got, err := digestFile(ctx, filepath.Join(options.Directory, name))
		if err != nil {
			return err
		}
		if want != got {
			return fmt.Errorf("prepared ROM changed: %s", name)
		}
	}
	for name, size := range map[string]int64{"Disk.img": int64(bundle.DiskGiB) << 30, "nvram.bin": 33570816, "SEPStorage": 512 << 10} {
		info, err := os.Stat(filepath.Join(options.Directory, name))
		if err != nil || !info.Mode().IsRegular() || info.Size() != size {
			return fmt.Errorf("prepared storage changed: %s", name)
		}
	}
	return nil
}

func (d Driver) obtain(ctx context.Context, source Image, destination string, progress func(string, int64, int64)) (imageReceipt, error) {
	if source.Directory != "" {
		n, hash, err := treeDigest(ctx, source.Directory)
		if err != nil {
			return imageReceipt{}, err
		}
		progress("已检查预解包固件目录", n, n)
		return imageReceipt{Directory: true, Path: source.Directory, Bytes: n, ObservedSHA256: hash}, nil
	}
	if source.Object != nil {
		cache, err := d.downloadCache()
		if err != nil {
			return imageReceipt{}, err
		}
		defer cache.Close()
		result, err := cache.Fetch(ctx, *source.Object, func(p store.Progress) { progress(p.Stage, p.Bytes, p.Total) })
		if err != nil {
			return imageReceipt{}, err
		}
		return imageReceipt{Path: result.Path, Bytes: result.Bytes, ObservedSHA256: result.SHA256, ChecksumVerified: true}, nil
	}
	if source.URL != "" {
		cache, err := d.downloadCache()
		if err != nil {
			return imageReceipt{}, err
		}
		defer cache.Close()
		if d.HTTPClient != nil {
			client := *d.HTTPClient
			cache.Client = &client
		}
		mirrorURL, mirrorHost := d.firmwareMirror(source.URL)
		cache.Client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("固件下载重定向过多")
			}
			if mirrorHost != "" && via[0].URL.Host == mirrorHost {
				if req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Fragment != "" {
					return errors.New("镜像重定向必须保持 HTTPS")
				}
				return nil
			}
			return appleRedirect(req, via)
		}
		// Whole-archive verification, throttling and any existing download
		// checkpoint stay with the store that owns them.
		if source.SHA256 == "" && cache.LimitBytesPerSecond == 0 && !hasArchiveDownload(destination) {
			if receipt, handled, err := tryObtainRemoteZIP(ctx, cache, source.URL, mirrorURL, destination, progress); handled {
				return receipt, err
			}
		}
		update := func(p store.Progress) {
			label := "下载 Apple 固件"
			if p.Stage == "verify" {
				label = "计算并记录本地文件摘要"
				// 摘要扫描不重新下载字节，下载进度保持已收到的完整长度。
				p.Bytes = p.Total
			}
			if p.Stage == "complete" {
				label = "固件文件已下载"
			}
			progress(label, p.Bytes, p.Total)
		}
		var result store.Result
		if source.SHA256 != "" {
			urls := []string{source.URL}
			if mirrorURL != "" {
				urls = []string{mirrorURL, source.URL}
			}
			result, err = cache.Fetch(ctx, store.Artifact{ID: filepath.Base(destination), URLs: urls, SHA256: source.SHA256}, update)
		} else {
			if mirrorURL != "" {
				result, err = cache.DownloadSource(ctx, mirrorURL, destination+".mirror", update)
				if err != nil && ctx.Err() == nil {
					result, err = cache.DownloadSource(ctx, source.URL, destination, update)
				}
			} else {
				result, err = cache.DownloadSource(ctx, source.URL, destination, update)
			}
		}
		if err != nil {
			return imageReceipt{}, err
		}
		return imageReceipt{Path: result.Path, Bytes: result.Bytes, ObservedSHA256: result.SHA256, ChecksumVerified: source.SHA256 != ""}, nil
	}
	n, hash, err := digestFile(ctx, source.Path)
	if err != nil {
		return imageReceipt{}, err
	}
	if source.SHA256 != "" && !strings.EqualFold(source.SHA256, hash) {
		return imageReceipt{}, errors.New("local IPSW SHA-256 mismatch")
	}
	progress("本地 IPSW 字节已检查", n, n)
	return imageReceipt{Path: source.Path, Bytes: n, ObservedSHA256: hash, ChecksumVerified: source.SHA256 != ""}, nil
}

func hasArchiveDownload(destination string) bool {
	for _, base := range []string{destination, destination + ".mirror"} {
		for _, suffix := range []string{"", ".part", ".json", ".chunks"} {
			if _, err := os.Lstat(base + suffix); !errors.Is(err, os.ErrNotExist) {
				return true
			}
		}
	}
	return false
}

func tryObtainRemoteZIP(ctx context.Context, cache *store.Cache, originURL, mirrorURL, destination string, progress func(string, int64, int64)) (imageReceipt, bool, error) {
	var product, board string
	var match func(string) bool
	switch filepath.Base(destination) {
	case "cloudos.ipsw":
		board, match = "vphone600ap", iosbuild.CloudOSMergeMatcher
	case "iphone.ipsw":
		// Keep the complete restore source, including separate Cryptex images.
		product, match = "iPhone17,3", func(string) bool { return true }
	default:
		return imageReceipt{}, false, nil
	}
	urls := []string{originURL}
	if mirrorURL != "" {
		urls = []string{mirrorURL, originURL}
	}
	for _, rawURL := range urls {
		rz, err := iosbuild.OpenRemoteZIP(ctx, cache.Client, rawURL)
		if ctx.Err() != nil {
			return imageReceipt{}, true, ctx.Err()
		}
		if err != nil || product != "" && !rz.CanResume() {
			continue
		}
		if _, err := rz.Inspect(product, board); err != nil {
			if rawURL != originURL && ctx.Err() == nil {
				continue
			}
			return imageReceipt{}, true, err
		}
		dir := filepath.Dir(destination)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return imageReceipt{}, true, err
		}
		tree, err := os.MkdirTemp(dir, filepath.Base(destination)+".tree-")
		if err != nil {
			return imageReceipt{}, true, err
		}
		opts := iosbuild.RemoteExtractOptions{
			Concurrency: cache.Connections,
			Progress: func(_ string, done, total int64) {
				progress("按需分片拉取固件", done, total)
			},
		}
		if product != "" {
			opts.ResumeDir = destination + ".ranges"
		}
		files, err := rz.ExtractSelected(ctx, tree, match, opts)
		if err != nil {
			_ = os.RemoveAll(tree)
			if ctx.Err() != nil {
				return imageReceipt{}, true, ctx.Err()
			}
			if rawURL != originURL {
				continue
			}
			// Never start a second full transfer after a failed resumable one.
			return imageReceipt{}, !errors.Is(err, iosbuild.ErrRangeUnsupported), err
		}
		// This private tree contains only the files just hashed by the
		// extractor. Verify and build independently re-read the checkpoint.
		n, hash := digestTreeFiles(files)
		progress("固件按需拉取并校验完成", n, n)
		return imageReceipt{Directory: true, Path: tree, Bytes: n, ObservedSHA256: hash}, true, nil
	}
	return imageReceipt{}, false, nil
}

func (d Driver) firmwareMirror(source string) (string, string) {
	if d.DownloadOptions == nil || d.DownloadOptions.DownloadSource != "auto" || d.DownloadOptions.Mirror == "" {
		return "", ""
	}
	base, err := url.Parse(d.DownloadOptions.Mirror)
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.Fragment != "" {
		return "", ""
	}
	original, err := url.Parse(source)
	if err != nil || original.Host == "" {
		return "", ""
	}
	if path.Ext(base.Path) != ".ipsw" {
		base.Path = path.Join(base.Path, path.Base(original.Path))
	}
	base.RawQuery = ""
	base.ForceQuery = false
	return base.String(), base.Host
}

func verifiedImages(ctx context.Context, work string) (imageReceipt, imageReceipt, error) {
	var images [2]imageReceipt
	for i, name := range []string{"iphone", "cloudos"} {
		if err := readJSON(filepath.Join(work, name+".json"), &images[i]); err != nil {
			return images[0], images[1], err
		}
		n, hash, err := imageDigest(ctx, images[i])
		if err != nil {
			return images[0], images[1], err
		}
		if n != images[i].Bytes || hash != images[i].ObservedSHA256 {
			return images[0], images[1], fmt.Errorf("%s IPSW changed since the saved checkpoint", name)
		}
	}
	return images[0], images[1], nil
}

func inspectImage(image imageReceipt, product, board string) (iosbuild.FirmwareInfo, error) {
	if image.Directory {
		return inspectTree(image.Path, product, board)
	}
	return iosbuild.InspectIPSW(image.Path, product, board)
}

func imageDigest(ctx context.Context, image imageReceipt) (int64, string, error) {
	if image.Directory {
		return treeDigest(ctx, image.Path)
	}
	return digestFile(ctx, image.Path)
}

func (d Driver) buildFirmware(ctx context.Context, r provision.Record, work string, p Inputs, progress func(string, int64, int64)) error {
	if _, err := os.Stat(filepath.Join(work, "firmware")); err == nil {
		return verifyBuild(ctx, work)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := d.createBundle(ctx, r, p); err != nil {
		return err
	}
	var phone, cloud imageReceipt
	if err := readJSON(filepath.Join(work, "iphone.json"), &phone); err != nil {
		return err
	}
	if err := readJSON(filepath.Join(work, "cloudos.json"), &cloud); err != nil {
		return err
	}
	stage := filepath.Join(work, "firmware.partial")
	adopting := phone.Directory || cloud.Directory
	if !adopting {
		if err := os.RemoveAll(stage); err != nil {
			return err
		}
		defer os.RemoveAll(stage)
	}
	if err := os.MkdirAll(stage, 0700); err != nil {
		return err
	}
	var ready struct {
		TaskID string `json:"task_id"`
	}
	readyPath := filepath.Join(stage, "sources.json")
	err := readJSON(readyPath, &ready)
	if errors.Is(err, os.ErrNotExist) {
		for _, item := range []struct {
			image                imageReceipt
			name, product, board string
		}{{phone, "iPhone_Restore", p.Model, ""}, {cloud, "CloudOS", "", "vphone600ap"}} {
			destination := filepath.Join(stage, item.name)
			if item.image.Directory {
				current := item.image
				if _, err := os.Lstat(destination); err == nil {
					current.Path = destination
				}
				n, hash, err := imageDigest(ctx, current)
				if err != nil {
					return err
				}
				if n != item.image.Bytes || hash != item.image.ObservedSHA256 {
					return errors.New("extracted firmware changed since its checkpoint")
				}
				if _, err := inspectImage(current, item.product, item.board); err != nil {
					return err
				}
				if current.Path != destination {
					if current.Path == r.Request.Directory || strings.HasPrefix(stage, current.Path+string(filepath.Separator)) {
						return errors.New("firmware staging directory contains the VM or task workspace")
					}
					if err := os.Rename(current.Path, destination); err != nil {
						return fmt.Errorf("adopt extracted firmware on the same filesystem: %w", err)
					}
				}
			} else {
				if err := os.RemoveAll(destination); err != nil {
					return err
				}
				update := func(n, total int64) { progress("解包 "+item.name, n, total) }
				var extracted iosbuild.ExtractResult
				if item.name == "CloudOS" {
					extracted, err = iosbuild.ExtractCloudOSForMerge(ctx, item.image.Path, destination, "", update)
				} else {
					extracted, err = iosbuild.ExtractIPSW(ctx, item.image.Path, destination, item.product, item.board, "", update)
				}
				if err != nil {
					return err
				}
				if extracted.ObservedSHA256 != item.image.ObservedSHA256 {
					return errors.New("IPSW changed while preparing firmware")
				}
			}
		}
		ready.TaskID = r.Task.ID
		if err = writeJSON(readyPath, ready); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if ready.TaskID != r.Task.ID {
		return errors.New("firmware staging belongs to a different task")
	}
	if _, err = iosbuild.MergeRestoreTree(ctx, filepath.Join(stage, "iPhone_Restore"), filepath.Join(stage, "CloudOS"), func(name string) { progress("合并 "+name, 0, 0) }); err != nil {
		return err
	}
	for _, name := range []string{"config.plist", "OpenAVB.bin", "OpenSEP.bin"} {
		if err := copyComponent(ctx, filepath.Join(r.Request.Directory, name), filepath.Join(stage, name)); err != nil {
			return err
		}
	}
	patch := d.Patch
	if patch == nil {
		patch = iosbuild.RunFirmware
	}
	records := filepath.Join(stage, "patch-records.json")
	if err = os.Remove(records); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = patch(ctx, iosbuild.FirmwareOptions{Helper: p.FirmwareHelper, VMDirectory: stage, RecordsPath: records, Preset: "standard"}, func(p iosbuild.FirmwareProgress) { progress(p.Log, 0, 0) }); err != nil {
		return err
	}
	output := filepath.Join(work, "firmware")
	if _, err = os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		return errors.New("prepared firmware output already exists without a completion receipt; retained for inspection")
	}
	receipt := buildReceipt{RestoreDirectory: filepath.Join(output, "iPhone_Restore"), Files: map[string]string{}}
	for _, name := range []string{"iPhone_Restore/BuildManifest.plist", "iPhone_Restore/Restore.plist", "patch-records.json"} {
		_, hash, err := digestFile(ctx, filepath.Join(stage, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		receipt.Files[name] = hash
	}
	if err = writeJSON(filepath.Join(stage, "completion.json"), receipt); err != nil {
		return err
	}
	return os.Rename(stage, output)
}

func verifyBuild(ctx context.Context, work string) error {
	var receipt buildReceipt
	output := filepath.Join(work, "firmware")
	if err := readJSON(filepath.Join(output, "completion.json"), &receipt); err != nil {
		return err
	}
	if receipt.RestoreDirectory != filepath.Join(output, "iPhone_Restore") || len(receipt.Files) != 3 {
		return errors.New("invalid firmware completion receipt")
	}
	names := []string{"iPhone_Restore/BuildManifest.plist", "iPhone_Restore/Restore.plist", "patch-records.json"}
	if receipt.ImportedSHA256 != "" {
		names[2] = "prepared-source.json"
		_, hash, err := treeDigest(ctx, receipt.RestoreDirectory)
		if err != nil {
			return err
		}
		if hash != receipt.ImportedSHA256 {
			return errors.New("imported restore firmware changed since preparation")
		}
	}
	for _, name := range names {
		_, hash, err := digestFile(ctx, filepath.Join(output, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		if hash != receipt.Files[name] {
			return fmt.Errorf("prepared firmware receipt mismatch: %s", name)
		}
	}
	return nil
}
