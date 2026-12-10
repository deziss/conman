package agent

import (
	"context"
	"regexp"
	"strings"

	"github.com/shirou/gopsutil/v3/disk"
	gnet "github.com/shirou/gopsutil/v3/net"
)

// wholeDiskName matches whole-disk devices. Partitions and device-mapper nodes
// are excluded so the same bytes are not counted twice.
var wholeDiskName = regexp.MustCompile(`^(sd[a-z]+|vd[a-z]+|xvd[a-z]+|hd[a-z]+|nvme\d+n\d+|mmcblk\d+)$`)

// sumHostNetwork totals rx and tx over all interfaces except loopback.
func sumHostNetwork(nics []gnet.IOCountersStat) (rx, tx uint64) {
	for _, n := range nics {
		if n.Name == "lo" {
			continue
		}
		rx += n.BytesRecv
		tx += n.BytesSent
	}
	return rx, tx
}

// sumHostDisks totals read and write bytes over whole disks. If none match (an
// unusual naming scheme), it falls back to every device except loop and ram.
func sumHostDisks(disks map[string]disk.IOCountersStat) (read, write uint64) {
	matched := false
	for name := range disks {
		if wholeDiskName.MatchString(name) {
			matched = true
			break
		}
	}
	for name, d := range disks {
		if matched {
			if !wholeDiskName.MatchString(name) {
				continue
			}
		} else if strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") {
			continue
		}
		read += d.ReadBytes
		write += d.WriteBytes
	}
	return read, write
}

// collectHostIO stores cumulative host network and disk counters on the stats
// snapshot. The backend turns them into rates.
func (a *Agent) collectHostIO(ctx context.Context) {
	nics, nicErr := gnet.IOCountersWithContext(ctx, true)
	disks, diskErr := disk.IOCountersWithContext(ctx)

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stats == nil {
		return
	}
	if nicErr == nil {
		a.stats.NetworkRx, a.stats.NetworkTx = sumHostNetwork(nics)
	}
	if diskErr == nil {
		a.stats.DiskRead, a.stats.DiskWrite = sumHostDisks(disks)
	}
}
