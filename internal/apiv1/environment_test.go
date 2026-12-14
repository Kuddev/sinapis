package apiv1

import (
	"context"
	"reflect"
	"testing"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/protobuf/proto"
)

func environmentFixture() uiapi.Environment {
	return uiapi.Environment{
		OS: "windows", Arch: "amd64", CPUs: 12, MemoryGiB: 32, FreeDiskGiB: 128,
		Checked: true, CheckedAt: time.Date(2026, 12, 4, 22, 0, 1, 123456789, time.UTC),
		Elapsed: 1700*time.Millisecond + 17*time.Nanosecond, Engines: []string{uiapi.NativeIOSEngine},
		Checks: []uiapi.Check{
			{ID: "disk", Name: "磁盘空间", State: "fail", Detail: "需要释放空间", Fix: "打开存储设置", Engines: []string{uiapi.NativeIOSEngine}, Blocking: true,
				Repair: &uiapi.CheckRepair{Steps: []string{"清理缓存", "重新检测"}, Commands: []string{`example.exe --path "C:\Data"`}, Action: &uiapi.CheckAction{ID: "windows.storage", Available: true}}},
			{ID: "host", Name: "宿主检查", State: "warn", Repair: &uiapi.CheckRepair{Steps: []string{"检查宿主设置"}}},
			{ID: "gpu", State: "fail", Repair: &uiapi.CheckRepair{Action: &uiapi.CheckAction{ID: "windows.features", Available: false}}},
			{ID: "cpu", State: "pass"},
		},
	}
}

func TestEnvironmentMetadataSurvivesProtobufRoundTrip(t *testing.T) {
	want := environmentFixture()
	wire := snapshot(uiapi.Snapshot{Environment: want})
	if wire.Environment.CheckedAtUnixNs != want.CheckedAt.UnixNano() || wire.Environment.ElapsedNs != int64(want.Elapsed) {
		t.Fatal("report timing lost nanosecond precision")
	}
	data, err := proto.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	var decoded pb.Snapshot
	if err := proto.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if got := snapshotUI(&decoded).Environment; !reflect.DeepEqual(got, want) {
		t.Fatalf("report metadata lost: got %+v, want %+v", got, want)
	}
}

func TestEnvironmentConversionsOwnNestedMetadata(t *testing.T) {
	want := environmentFixture()
	source := want.Clone()
	wire := snapshot(uiapi.Snapshot{Environment: source})
	source.Engines[0] = "changed"
	source.Checks[0].Engines[0] = "changed"
	source.Checks[0].Repair.Steps[0] = "changed"
	source.Checks[0].Repair.Commands[0] = "changed"
	source.Checks[0].Repair.Action.ID = "changed"
	got := snapshotUI(wire).Environment
	if !reflect.DeepEqual(got, want) {
		t.Fatal("protobuf message shares report metadata with its publisher")
	}
	wire.Environment.Engines[0] = "changed"
	wire.Environment.Checks[0].Engines[0] = "changed"
	wire.Environment.Checks[0].Repair.Steps[0] = "changed"
	wire.Environment.Checks[0].Repair.Commands[0] = "changed"
	wire.Environment.Checks[0].Repair.Action.Id = "changed"
	if !reflect.DeepEqual(got, want) {
		t.Fatal("UI report shares metadata with its wire message")
	}
}

func TestEnvironmentLegacyPayloadKeepsMetadataUnknown(t *testing.T) {
	wire := &pb.Snapshot{Environment: &pb.Environment{Checked: true, Checks: []*pb.Check{{Id: "disk", State: "warn"}, nil}}}
	got := snapshotUI(wire).Environment
	if !got.CheckedAt.IsZero() || got.Elapsed != 0 || len(got.Engines) != 0 || got.Checks[0].Blocking || got.Checks[0].Repair != nil || len(got.Checks[0].Engines) != 0 {
		t.Fatal("legacy report invented timing, repair or blocking metadata")
	}
	if !reflect.DeepEqual(got.Checks[1], uiapi.Check{}) {
		t.Fatal("nil check was not tolerated")
	}
	if !reflect.DeepEqual(snapshotUI(&pb.Snapshot{}).Environment, uiapi.Environment{}) {
		t.Fatal("missing report created metadata")
	}
	if result := snapshot(uiapi.Snapshot{}).Environment; result.CheckedAtUnixNs != 0 || result.ElapsedNs != 0 || len(result.Engines) != 0 {
		t.Fatal("empty UI report created wire metadata")
	}
}

type reportBackendFixture struct {
	uiapi.Backend
	report  uiapi.Environment
	request chan uiapi.Request
}

func (b *reportBackendFixture) Load(context.Context) (uiapi.Snapshot, error) {
	return uiapi.Snapshot{Environment: b.report.Clone()}, nil
}

func (b *reportBackendFixture) Run(_ context.Context, r uiapi.Request, emit func(uiapi.Event)) (uiapi.Event, error) {
	b.request <- r
	snap := uiapi.Snapshot{Environment: b.report.Clone()}
	emit(uiapi.Event{Stage: "doctor.result", Snapshot: &snap})
	return uiapi.Event{Stage: "doctor.result", Snapshot: &snap}, nil
}

func TestEnvironmentMetadataReachesLoadAndDoctorResults(t *testing.T) {
	want := environmentFixture()
	backend := &reportBackendFixture{report: want, request: make(chan uiapi.Request, 1)}
	c, _, _ := startDisplayAPI(t, false, func(s *Server) { s.Backend = backend })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	snap, err := c.Load(ctx)
	if err != nil || !reflect.DeepEqual(snap.Environment, want) {
		t.Fatal("environment lost in initial RPC snapshot", snap.Environment, err)
	}
	var progress []uiapi.Event
	final, err := c.Run(ctx, uiapi.Request{Action: "doctor", Engine: uiapi.NativeIOSEngine}, func(e uiapi.Event) { progress = append(progress, e) })
	if err != nil || final.Snapshot == nil || !reflect.DeepEqual(final.Snapshot.Environment, want) {
		t.Fatal("environment lost in final doctor result", final, err)
	}
	if len(progress) != 1 || progress[0].Stage != "doctor.result" || progress[0].Snapshot == nil || !reflect.DeepEqual(progress[0].Snapshot.Environment, want) {
		t.Fatal("environment lost in streamed doctor result", progress)
	}
	if request := receive(t, backend.request); request.Action != "doctor" || request.Engine != uiapi.NativeIOSEngine {
		t.Fatal("doctor engine selection was lost", request)
	}
}
