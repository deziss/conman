// Package gpu reads NVIDIA GPU telemetry by running nvidia-smi. It is CGO-free
// on purpose: the agent binary must stay a static build.
package gpu

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"conman-agent/pkg/protocol"
)

// Runner executes an external command and returns its stdout. Tests inject
// fixture output through it.
type Runner interface {
	Output(ctx context.Context, name string, args ...string) ([]byte, error)
}

type execRunner struct{}

func (execRunner) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// Process is one compute process on a GPU. PIDs are host PIDs.
type Process struct {
	PID         int
	GPUUUID     string
	MemoryBytes uint64
	SMPercent   float64
}

// ContainerUsage is the GPU share of one container.
type ContainerUsage struct {
	SMPercent   float64
	MemoryBytes uint64
}

// Collector runs nvidia-smi.
type Collector struct {
	binary string
	runner Runner
}

// NewCollector returns a collector that runs binary through runner. A nil
// runner uses os/exec.
func NewCollector(binary string, runner Runner) *Collector {
	if runner == nil {
		runner = execRunner{}
	}
	if binary == "" {
		binary = "nvidia-smi"
	}
	return &Collector{binary: binary, runner: runner}
}

// Enabled resolves the COLLECT_GPU setting. "true" and "false" are explicit;
// anything else (normally "auto") enables collection only when lookPath finds
// nvidia-smi.
func Enabled(mode string, lookPath func(string) (string, error)) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	_, err := lookPath("nvidia-smi")
	return err == nil
}

// Devices returns the host's GPUs.
func (c *Collector) Devices(ctx context.Context) ([]protocol.GPUStats, error) {
	out, err := c.runner.Output(ctx, c.binary,
		"--query-gpu=index,uuid,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw",
		"--format=csv,noheader,nounits")
	if err != nil {
		return nil, err
	}
	return ParseDevices(out)
}

// Processes returns the GPU compute processes with their memory use and SM
// utilisation. pmon is only run when there is at least one process.
func (c *Collector) Processes(ctx context.Context) ([]Process, error) {
	out, err := c.runner.Output(ctx, c.binary,
		"--query-compute-apps=pid,gpu_uuid,used_memory", "--format=csv,noheader,nounits")
	if err != nil {
		return nil, err
	}
	procs, err := ParseComputeApps(out)
	if err != nil || len(procs) == 0 {
		return procs, err
	}

	pmon, err := c.runner.Output(ctx, c.binary, "pmon", "-c", "1", "-s", "u")
	if err != nil {
		// Memory attribution still works without per-process SM%.
		return procs, nil
	}
	sm, err := ParsePmon(pmon)
	if err != nil {
		return procs, nil
	}
	for i := range procs {
		procs[i].SMPercent = sm[procs[i].PID]
	}
	return procs, nil
}

// ParseDevices parses `--query-gpu ... --format=csv,noheader,nounits`. Memory is
// reported in MiB and converted to bytes. Fields such as "[N/A]" become zero.
func ParseDevices(out []byte) ([]protocol.GPUStats, error) {
	records, err := readCSV(out)
	if err != nil {
		return nil, err
	}
	var devices []protocol.GPUStats
	for _, r := range records {
		if len(r) < 8 {
			continue
		}
		index, err := strconv.Atoi(r[0])
		if err != nil {
			continue
		}
		devices = append(devices, protocol.GPUStats{
			Index:        index,
			UUID:         r[1],
			Name:         r[2],
			UtilPercent:  num(r[3]),
			MemoryUsed:   mibToBytes(r[4]),
			MemoryTotal:  mibToBytes(r[5]),
			TemperatureC: num(r[6]),
			PowerW:       num(r[7]),
		})
	}
	return devices, nil
}

// ParseComputeApps parses `--query-compute-apps=pid,gpu_uuid,used_memory`.
// Rows whose PID is not a number (for example "[N/A]" on MIG or vGPU hosts, or
// a "No running processes" notice) are skipped.
func ParseComputeApps(out []byte) ([]Process, error) {
	records, err := readCSV(out)
	if err != nil {
		return nil, err
	}
	var procs []Process
	for _, r := range records {
		if len(r) < 3 {
			continue
		}
		pid, err := strconv.Atoi(r[0])
		if err != nil {
			continue
		}
		procs = append(procs, Process{
			PID:         pid,
			GPUUUID:     r[1],
			MemoryBytes: mibToBytes(r[2]),
		})
	}
	return procs, nil
}

// ParsePmon parses `nvidia-smi pmon -c 1 -s u`. Column 0 is the GPU index,
// column 1 the PID and column 3 the SM utilisation. "-" means no value. The
// result sums SM% per PID across GPUs.
func ParsePmon(out []byte) (map[int]float64, error) {
	sm := make(map[int]float64)
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		pid, err := strconv.Atoi(f[1])
		if err != nil {
			continue
		}
		sm[pid] += num(f[3])
	}
	return sm, nil
}

// AttributeToContainers sums process usage per container. pidOwner maps host PID
// to container ID. Processes with no owner are returned separately so the
// caller can decide whether to fall back to a wider search.
func AttributeToContainers(procs []Process, pidOwner map[int]string) (map[string]ContainerUsage, []Process) {
	usage := make(map[string]ContainerUsage)
	var unowned []Process
	for _, p := range procs {
		owner, ok := pidOwner[p.PID]
		if !ok {
			unowned = append(unowned, p)
			continue
		}
		u := usage[owner]
		u.SMPercent += p.SMPercent
		u.MemoryBytes += p.MemoryBytes
		usage[owner] = u
	}
	return usage, unowned
}

func readCSV(out []byte) ([][]string, error) {
	r := csv.NewReader(bytes.NewReader(out))
	r.TrimLeadingSpace = true
	r.FieldsPerRecord = -1
	var records [][]string
	for {
		rec, err := r.Read()
		if err == io.EOF {
			return records, nil
		}
		if err != nil {
			return records, fmt.Errorf("parse nvidia-smi csv: %w", err)
		}
		records = append(records, rec)
	}
}

// num parses a numeric field. Anything nvidia-smi cannot give (for example
// "[N/A]" or "[Not Supported]") is zero.
func num(s string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return v
}

func mibToBytes(s string) uint64 {
	v := num(s)
	if v <= 0 {
		return 0
	}
	return uint64(v * 1024 * 1024)
}
