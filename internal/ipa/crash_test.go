package ipa

import (
	"bytes"
	"strings"
	"testing"
)

func TestIPSMigrationStackshot(t *testing.T) {
	raw := `{"bug_type":"288","name":"stacks+com.apple.datamigrator","incident_id":"not-for-output"}
{"reason":"userspace panic: datamigrator plugin SpringBoard.migrator hang","processByPid":{
"103":{"procname":"iconservicesagent","userTimeTask":29,"systemTimeTask":4},
"99":{"procname":"MTLCompilerService","userTimeTask":93,"threadById":{"334":{"userTime":42,"systemTime":0.5,"name":"compiler"}}},
"12":{"procname":"backboardd","userTimeTask":150.1,"systemTimeTask":6.9,"threadById":{"108":{"userTime":23}}},
"1":{"procname":"launchd","cpuTime":2}}}`
	r, err := DiagnoseIPS([]byte(raw))
	if err != nil || r.Cause != "migration_watchdog" || r.BugType != "288" || len(r.TopProcesses) != 4 || r.TopProcesses[0].Process != "backboardd" || r.TopProcesses[0].Seconds != 157 ||
		len(r.TopThreads) != 2 || r.TopThreads[0].Seconds != 42.5 || r.TopThreads[0].PID != "99" || r.TopThreads[0].TID != "334" {
		t.Fatal(r, err)
	}
}

func TestIPSMailMigration(t *testing.T) {
	for _, in := range []string{
		`panic(cpu 1 caller 0x0): userspace panic: datamigrator plugin MobileMailMigrator.migrator hang`,
		`{"bug_type":"288","reason":"userspace panic: datamigrator plugin MobileMailMigrator.migrator hang"}`,
	} {
		r, err := DiagnoseIPS([]byte(in))
		if err != nil || r.Cause != "migration_watchdog" || !strings.Contains(r.Advice, "MobileMailMigrator") || strings.Contains(r.Advice, "MTLCompilerService") {
			t.Fatal(r, err)
		}
	}
}

func TestIPSDecisions(t *testing.T) {
	for _, v := range []struct{ cause, data string }{
		{"jetsam_oom", `{"exception":{"type":"EXC_RESOURCE","subtype":"RESOURCE_TYPE_MEMORY"}}`},
		{"jetsam_oom", `{"bug_type":298,"processes":[{"name":"Test","reason":"per-process-limit","cpuTime":2}]}`},
		{"jetsam_oom", `{"exception":{"type":"EXC_RESOURCE","subtype":"RESOURCE_TYPE_MEMORY"},"termination":{"namespace":"JETSAM"}}`},
		{"code_signature", `{"exception":{"type":"EXC_BAD_ACCESS"},"termination":{"namespace":"CODESIGNING","code":2,"indicator":"Invalid Page"}}`},
		{"entitlement_denied", `Termination Reason: Code Signature Invalid, missing required entitlement`},
		{"watchdog", `{"termination":{"namespace":"FRONTBOARD","code":2343432205}}`},
		{"watchdog", `Termination Reason: Namespace RUNNINGBOARD, Code 0x8badf00d`},
		{"dyld_missing_library", `{"termination":{"namespace":"DYLD","code":1,"indicator":"Library missing","details":["Library not loaded: @rpath/Foo.framework/Foo"]}}`},
		{"unknown", `{"exception":{"type":"EXC_BAD_ACCESS"},"usedImages":[{"name":"JetsamEvent codesigning watchdog"}]}`},
		{"unknown", `{"exception":{"type":"EXC_RESOURCE","subtype":"RESOURCE_TYPE_CPU"},"termination":{"namespace":"RESOURCE","code":1}}`},
	} {
		r, err := DiagnoseIPS([]byte(v.data))
		if err != nil || r.Cause != v.cause || r.Advice == "" {
			t.Fatal(r, err)
		}
		if v.cause == "dyld_missing_library" && r.MissingLibrary != "@rpath/Foo.framework/Foo" {
			t.Fatal(r)
		}
	}
}

func TestIPSTextAndMalformed(t *testing.T) {
	data := `{"bug_type":"309","bundleID":"dev.test"}
Process: Example [55]
Exception Type: EXC_CRASH (SIGABRT)
Termination Reason: Namespace DYLD, Code 1
Library not loaded: @rpath/Swift.dylib
CPU Time: 8.3s
Thread 0x13 Dispatch queue: main
CPU Time: 1200 ms
Process: compiler [56]
CPU Time: 8.4 seconds`
	r, err := DiagnoseIPS([]byte(data))
	if err != nil || r.MissingLibrary != "@rpath/Swift.dylib" || r.Process != "Example" || r.BundleID != "dev.test" || len(r.TopThreads) != 1 || r.TopThreads[0].Seconds != 1.2 || len(r.TopProcesses) != 2 || r.TopProcesses[0].PID != "56" {
		t.Fatal(r, err)
	}
	for _, bad := range []string{"", "junk", "{}", "{", "{}\n{\"reason\":", "\xff", "\x00", `{"threads":"not an array"}`} {
		if _, err := DiagnoseIPS([]byte(bad)); err == nil {
			t.Fatal(bad)
		}
	}
	if _, err := DiagnoseIPS(bytes.Repeat([]byte{'x'}, MaxIPSBytes+1)); err == nil {
		t.Fatal("unbounded input")
	}
	r, err = DiagnoseIPS([]byte("Termination Reason: " + strings.Repeat("过", 1000)))
	if err != nil || len(r.Termination) > 512 {
		t.Fatal(err)
	}
}
