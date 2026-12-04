//go:build ignore

package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"github.com/Kuddev/mujica-ui/tools/winres"
	"github.com/Kuddev/sinapis/internal/design"
	"image/png"
	"os"
	"path/filepath"
)

func main() {
	out := flag.String("out", "assets/icons", "asset directory")
	exe := flag.String("exe", "", "Windows executable to patch")
	version := flag.String("version", "0.1.1", "file version")
	flag.Parse()
	if *exe != "" {
		data, err := os.ReadFile(*exe)
		must(err)
		icon, err := os.ReadFile(filepath.Join(*out, "icon.ico"))
		must(err)
		patched, err := winres.Patch(data, icon, winres.Info{Name: "Sinapis", Description: "芥子", Version: *version, Publisher: "Kuddev", Copyright: "Kuddev and contributors", File: "sinapis.exe"})
		must(err)
		must(os.WriteFile(*exe, patched, 0755))
		return
	}
	must(os.MkdirAll(*out, 0755))
	encode := func(size int, mono, white bool) []byte {
		var b bytes.Buffer
		must(png.Encode(&b, design.RenderAppIcon(size, mono, white)))
		return b.Bytes()
	}
	must(os.WriteFile(filepath.Join(*out, "icon.png"), encode(design.AppIconExportSize, false, false), 0644))
	must(os.WriteFile("internal/design/window-icon.png", encode(design.AppIconWindowSize, false, false), 0644))
	var ico bytes.Buffer
	binary.Write(&ico, binary.LittleEndian, [3]uint16{0, 1, uint16(len(design.AppIconSizes))})
	data := [][]byte{}
	offset := 6 + 16*len(design.AppIconSizes)
	for _, size := range design.AppIconSizes {
		p := encode(size, false, false)
		data = append(data, p)
		ico.Write([]byte{byte(size), byte(size), 0, 0})
		binary.Write(&ico, binary.LittleEndian, [2]uint16{1, 32})
		binary.Write(&ico, binary.LittleEndian, [2]uint32{uint32(len(p)), uint32(offset)})
		offset += len(p)
	}
	for _, p := range data {
		ico.Write(p)
	}
	must(os.WriteFile(filepath.Join(*out, "icon.ico"), ico.Bytes(), 0644))
	var chunks bytes.Buffer
	for _, item := range []struct {
		kind string
		size int
	}{{"ic07", 128}, {"ic08", 256}, {"ic09", 512}, {"ic10", 1024}} {
		p := encode(item.size, false, false)
		chunks.WriteString(item.kind)
		binary.Write(&chunks, binary.BigEndian, uint32(len(p)+8))
		chunks.Write(p)
	}
	var icns bytes.Buffer
	icns.WriteString("icns")
	binary.Write(&icns, binary.BigEndian, uint32(chunks.Len()+8))
	icns.Write(chunks.Bytes())
	must(os.WriteFile(filepath.Join(*out, "icon.icns"), icns.Bytes(), 0644))
	for _, size := range design.TrayIconSizes {
		for _, white := range []bool{false, true} {
			tone := "black"
			if white {
				tone = "white"
			}
			must(os.WriteFile(filepath.Join(*out, fmt.Sprintf("tray-%s-%d.png", tone, size)), encode(size, true, white), 0644))
		}
	}
}
func must(err error) {
	if err != nil {
		panic(err)
	}
}
