package agent

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"

	"sentra/internal/proto"
)

//go:embed metrics_windows.ps1
var windowsMetricsScript string

type windowsSnapshot struct {
	OSName, Build, CPUModel, MachineGuid string
	SMBIOSUUID                           string
	BootTime                             int64
	CPU                                  *uint64
	TotalKiB, FreeKiB                    uint64
	Volumes                              []struct {
		DeviceID        string
		Size, FreeSpace uint64
	}
	Network  []windowsNetwork
	DiskIO   []windowsDiskIO
	Physical []windowsPhysicalDisk
	Services []struct {
		Name  string
		State int
	}
}

type perfTime struct {
	Timestamp uint64 `json:"Timestamp_PerfTime"`
	Frequency uint64 `json:"Frequency_PerfTime"`
}

type windowsNetwork struct {
	perfTime
	Name                                         string
	BytesReceivedPersec, BytesSentPersec         uint64
	PacketsReceivedErrors, PacketsOutboundErrors uint64
}

type windowsDiskIO struct {
	perfTime
	Name                 string
	DiskReadBytesPersec  uint64
	DiskWriteBytesPersec uint64
	ReadTime             uint64 `json:"AvgDisksecPerRead"`
	ReadOperations       uint64 `json:"AvgDisksecPerRead_Base"`
	WriteTime            uint64 `json:"AvgDisksecPerWrite"`
	WriteOperations      uint64 `json:"AvgDisksecPerWrite_Base"`
}

type windowsPhysicalDisk struct {
	ID, Name, Bus, Health                      string
	Temperature, Wear, ReadErrors, WriteErrors *uint64
}

type Collector struct {
	last         windowsSnapshot
	lastDiskRead time.Time
	physical     []windowsPhysicalDisk
	lastError    string
}

func NewCollector() *Collector { return &Collector{} }

func powershell(ctx context.Context, script string, env ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	encoded := utf16.Encode([]rune(script))
	data := make([]byte, len(encoded)*2)
	for i, r := range encoded {
		binary.LittleEndian.PutUint16(data[2*i:], r)
	}
	path := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, path, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(data))
	cmd.Env = append(os.Environ(), env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return out, err
}

func readWindowsSnapshot(ctx context.Context, services []string, readDisks bool) (windowsSnapshot, error) {
	var data windowsSnapshot
	serviceSetting, _ := json.Marshal(services)
	readDiskSetting := "SENTRA_READ_PHYSICAL_DISKS=0"
	if readDisks {
		readDiskSetting = "SENTRA_READ_PHYSICAL_DISKS=1"
	}
	out, err := powershell(ctx, windowsMetricsScript, "SENTRA_WINDOWS_SERVICES="+string(serviceSetting), readDiskSetting)
	if err != nil {
		return data, err
	}
	err = json.Unmarshal(out, &data)
	return data, err
}

func (c *Collector) Collect(ctx context.Context, services []string) []proto.Sample {
	now := time.Now()
	readDisks := now.Sub(c.lastDiskRead) >= 5*time.Minute
	curr, err := readWindowsSnapshot(ctx, services, readDisks)
	if err != nil {
		if ctx.Err() == nil && err.Error() != c.lastError {
			log.Printf("сбор метрик Windows: %v", err)
		}
		c.lastError = err.Error()
		return nil
	}
	c.lastError = ""
	if readDisks {
		c.physical = curr.Physical
		c.lastDiskRead = now
	}
	previous := c.last
	c.last = curr
	return windowsSamples(curr, previous, c.physical, now)
}

func windowsSamples(curr, previous windowsSnapshot, physical []windowsPhysicalDisk, now time.Time) []proto.Sample {
	var samples []proto.Sample
	add := func(name string, value float64, labels map[string]string) {
		samples = append(samples, proto.Sample{Name: name, Value: value, Labels: labels})
	}
	if curr.CPU != nil {
		add(proto.MCPUUsage, float64(*curr.CPU), nil)
	}
	if curr.TotalKiB > 0 && curr.FreeKiB <= curr.TotalKiB {
		used := curr.TotalKiB - curr.FreeKiB
		add(proto.MMemUsedPct, 100*float64(used)/float64(curr.TotalKiB), nil)
		add(proto.MMemTotal, float64(curr.TotalKiB)*1024, nil)
		add(proto.MMemUsed, float64(used)*1024, nil)
	}
	if curr.BootTime > 0 && curr.BootTime <= now.Unix() {
		add(proto.MUptime, float64(now.Unix()-curr.BootTime), nil)
	}
	for _, d := range curr.Volumes {
		if d.Size == 0 || d.FreeSpace > d.Size || d.DeviceID == "" {
			continue
		}
		labels := map[string]string{"mount": d.DeviceID}
		add(proto.MFsUsedPct, 100*float64(d.Size-d.FreeSpace)/float64(d.Size), labels)
		add(proto.MFsFree, float64(d.FreeSpace), labels)
		add(proto.MFsTotal, float64(d.Size), labels)
	}
	for _, svc := range curr.Services {
		add(proto.MWinService, float64(svc.State), map[string]string{"service": svc.Name})
	}
	for _, d := range physical {
		labels := map[string]string{"disk": d.Name, "device": d.ID, "bus": d.Bus}
		status := map[string]int{"Healthy": 1, "Warning": 2, "Unhealthy": 3}
		add(proto.MWinDisk, float64(status[d.Health]), labels)
		for _, counter := range []struct {
			name  string
			value *uint64
		}{{proto.MWinDiskTemp, d.Temperature}, {proto.MWinDiskWear, d.Wear}, {proto.MWinDiskReadErrors, d.ReadErrors}, {proto.MWinDiskWriteErrors, d.WriteErrors}} {
			if counter.value != nil {
				add(counter.name, float64(*counter.value), labels)
			}
		}
	}
	oldNet := make(map[string]windowsNetwork, len(previous.Network))
	for _, row := range previous.Network {
		oldNet[row.Name] = row
	}
	for _, n := range curr.Network {
		old := oldNet[n.Name]
		seconds := n.secondsSince(old.perfTime)
		if seconds == 0 {
			continue
		}
		labels := map[string]string{"iface": n.Name}
		addRate(add, proto.MNetRx, n.BytesReceivedPersec, old.BytesReceivedPersec, seconds, labels)
		addRate(add, proto.MNetTx, n.BytesSentPersec, old.BytesSentPersec, seconds, labels)
		if n.PacketsOutboundErrors >= old.PacketsOutboundErrors && n.PacketsReceivedErrors >= old.PacketsReceivedErrors {
			add(proto.MNetErrors, float64(n.PacketsOutboundErrors-old.PacketsOutboundErrors+n.PacketsReceivedErrors-old.PacketsReceivedErrors)/seconds, labels)
		}
	}
	oldDisk := make(map[string]windowsDiskIO, len(previous.DiskIO))
	for _, row := range previous.DiskIO {
		oldDisk[row.Name] = row
	}
	for _, d := range curr.DiskIO {
		old := oldDisk[d.Name]
		seconds := d.secondsSince(old.perfTime)
		if seconds == 0 {
			continue
		}
		labels := map[string]string{"mount": d.Name}
		addRate(add, proto.MWinRead, d.DiskReadBytesPersec, old.DiskReadBytesPersec, seconds, labels)
		addRate(add, proto.MWinWrite, d.DiskWriteBytesPersec, old.DiskWriteBytesPersec, seconds, labels)
		if d.ReadOperations > old.ReadOperations && d.ReadTime >= old.ReadTime {
			add(proto.MWinReadMS, 1000*float64(d.ReadTime-old.ReadTime)/float64(d.Frequency)/float64(d.ReadOperations-old.ReadOperations), labels)
		}
		if d.WriteOperations > old.WriteOperations && d.WriteTime >= old.WriteTime {
			add(proto.MWinWriteMS, 1000*float64(d.WriteTime-old.WriteTime)/float64(d.Frequency)/float64(d.WriteOperations-old.WriteOperations), labels)
		}
	}
	return samples
}

func (t perfTime) secondsSince(old perfTime) float64 {
	if old.Timestamp == 0 || t.Timestamp <= old.Timestamp || t.Frequency == 0 || t.Frequency != old.Frequency {
		return 0
	}
	return float64(t.Timestamp-old.Timestamp) / float64(t.Frequency)
}

func addRate(add func(string, float64, map[string]string), name string, current, previous uint64, seconds float64, labels map[string]string) {
	if current >= previous {
		add(name, float64(current-previous)/seconds, labels)
	}
}

func Inventory(ctx context.Context, version string) proto.Inventory {
	snap, _ := readWindowsSnapshot(ctx, nil, false)
	return snap.inventory(version)
}

func (c *Collector) inventory(_ context.Context, version string) proto.Inventory {
	return c.last.inventory(version)
}

func (s windowsSnapshot) inventory(version string) proto.Inventory {
	inv := proto.Inventory{OS: "windows", OSName: s.OSName, Kernel: s.Build, CPUModel: s.CPUModel,
		BootTime: s.BootTime, MemTotal: s.TotalKiB * 1024, Arch: runtime.GOARCH, AgentVer: version, CPUCores: runtime.NumCPU(),
		SMBIOSUUID: s.SMBIOSUUID}
	inv.Hostname, _ = os.Hostname()
	if guid := strings.ToLower(strings.TrimSpace(s.MachineGuid)); guid != "" {
		inv.MachineID = fmt.Sprintf("windows:%x", sha256.Sum256([]byte(guid)))
	}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, _ := iface.Addrs()
			for _, addr := range addrs {
				if ip, ok := addr.(*net.IPNet); ok && ip.IP.To4() != nil && !ip.IP.IsLinkLocalUnicast() {
					inv.IPs = append(inv.IPs, ip.IP.String())
				}
			}
		}
	}
	return inv
}
