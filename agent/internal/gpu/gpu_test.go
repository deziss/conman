package gpu

import (
	"context"
	"errors"
	"testing"
)

const devicesFixture = `0, GPU-aaa, NVIDIA A100-SXM4-40GB, 35, 1024, 40960, 50, 120.50
1, GPU-bbb, NVIDIA T4, [N/A], [N/A], 15360, 41, [N/A]
`

const appsFixture = `1234, GPU-aaa, 500
5678, GPU-aaa, 100
9999, GPU-bbb, [N/A]
`

const pmonFixture = `# gpu        pid  type    sm   mem   enc   dec
# Idx          #   C/G     %     %     %     %
    0       1234     C    40    10     -     -
    0       5678     C     5     2     -     -
    1       9999     C     -     -     -     -
    1       1234     C    10     -     -     -
`

type fakeRunner struct {
	outputs map[string][]byte
	errs    map[string]error
	calls   []string
}

func (f *fakeRunner) Output(_ context.Context, name string, args ...string) ([]byte, error) {
	key := args[0]
	f.calls = append(f.calls, key)
	if err := f.errs[key]; err != nil {
		return nil, err
	}
	return f.outputs[key], nil
}

func TestParseDevicesConvertsMiBAndToleratesNA(t *testing.T) {
	devs, err := ParseDevices([]byte(devicesFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) != 2 {
		t.Fatalf("got %d devices", len(devs))
	}
	a := devs[0]
	if a.Index != 0 || a.UUID != "GPU-aaa" || a.Name != "NVIDIA A100-SXM4-40GB" || a.UtilPercent != 35 {
		t.Errorf("device 0 = %+v", a)
	}
	if a.MemoryUsed != 1024*1024*1024 || a.MemoryTotal != 40960*1024*1024 {
		t.Errorf("memory bytes = %d / %d", a.MemoryUsed, a.MemoryTotal)
	}
	if a.TemperatureC != 50 || a.PowerW != 120.5 {
		t.Errorf("temp/power = %v / %v", a.TemperatureC, a.PowerW)
	}
	b := devs[1]
	if b.UtilPercent != 0 || b.MemoryUsed != 0 || b.PowerW != 0 || b.MemoryTotal == 0 {
		t.Errorf("N/A handling: %+v", b)
	}
}

func TestParseComputeAppsKeepsNAMemoryAndSkipsNonNumericPID(t *testing.T) {
	procs, err := ParseComputeApps([]byte(appsFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(procs) != 3 {
		t.Fatalf("got %d procs: %+v", len(procs), procs)
	}
	if procs[0].PID != 1234 || procs[0].MemoryBytes != 500*1024*1024 {
		t.Errorf("proc0 = %+v", procs[0])
	}
}

func TestParsePmonSumsPerPIDAndSkipsDashes(t *testing.T) {
	sm, err := ParsePmon([]byte(pmonFixture))
	if err != nil {
		t.Fatal(err)
	}
	if sm[1234] != 50 || sm[5678] != 5 {
		t.Errorf("sm = %v", sm)
	}
	if sm[9999] != 0 {
		t.Errorf("dash row should be zero: %v", sm)
	}
}

func TestCollectorProcessesMergesPmon(t *testing.T) {
	r := &fakeRunner{outputs: map[string][]byte{
		"--query-compute-apps=pid,gpu_uuid,used_memory": []byte(appsFixture),
		"pmon": []byte(pmonFixture),
	}}
	c := NewCollector("nvidia-smi", r)
	procs, err := c.Processes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range procs {
		if p.PID == 1234 {
			found = true
			if p.SMPercent != 50 {
				t.Errorf("sm for 1234 = %v", p.SMPercent)
			}
		}
	}
	if !found {
		t.Fatal("pid 1234 missing")
	}
}

func TestCollectorSkipsPmonWhenNoProcesses(t *testing.T) {
	r := &fakeRunner{outputs: map[string][]byte{
		"--query-compute-apps=pid,gpu_uuid,used_memory": []byte("\n"),
	}}
	c := NewCollector("nvidia-smi", r)
	procs, err := c.Processes(context.Background())
	if err != nil || len(procs) != 0 {
		t.Fatalf("procs=%v err=%v", procs, err)
	}
	for _, call := range r.calls {
		if call == "pmon" {
			t.Fatal("pmon should not run without processes")
		}
	}
}

func TestCollectorPmonFailureKeepsMemory(t *testing.T) {
	r := &fakeRunner{
		outputs: map[string][]byte{"--query-compute-apps=pid,gpu_uuid,used_memory": []byte(appsFixture)},
		errs:    map[string]error{"pmon": errors.New("unsupported")},
	}
	procs, err := NewCollector("nvidia-smi", r).Processes(context.Background())
	if err != nil || len(procs) != 3 || procs[0].MemoryBytes == 0 {
		t.Fatalf("procs=%+v err=%v", procs, err)
	}
}

func TestCollectorPropagatesMissingBinary(t *testing.T) {
	r := &fakeRunner{errs: map[string]error{"--query-gpu=index,uuid,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw": errors.New("not found")}}
	if _, err := NewCollector("nvidia-smi", r).Devices(context.Background()); err == nil {
		t.Fatal("expected error")
	}
}

func TestAttributeToContainers(t *testing.T) {
	procs := []Process{
		{PID: 1, MemoryBytes: 10, SMPercent: 20},
		{PID: 2, MemoryBytes: 5, SMPercent: 5},
		{PID: 3, MemoryBytes: 7, SMPercent: 1},
	}
	usage, unowned := AttributeToContainers(procs, map[int]string{1: "c1", 2: "c1"})
	if u := usage["c1"]; u.MemoryBytes != 15 || u.SMPercent != 25 {
		t.Errorf("c1 = %+v", u)
	}
	if len(unowned) != 1 || unowned[0].PID != 3 {
		t.Errorf("unowned = %+v", unowned)
	}
}

func TestEnabled(t *testing.T) {
	found := func(string) (string, error) { return "/usr/bin/nvidia-smi", nil }
	missing := func(string) (string, error) { return "", errors.New("no") }
	cases := []struct {
		mode string
		look func(string) (string, error)
		want bool
	}{
		{"true", missing, true},
		{"false", found, false},
		{"auto", found, true},
		{"auto", missing, false},
		{"", missing, false},
	}
	for _, tc := range cases {
		if got := Enabled(tc.mode, tc.look); got != tc.want {
			t.Errorf("Enabled(%q) = %v, want %v", tc.mode, got, tc.want)
		}
	}
}
