package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The server's configuration: what the machine is and what runs it. Hardware and load come
// from the host's /proc, the rest from Docker, so it is right even though the panel is a container.

type systemInfo struct {
	Hostname      string     `json:"hostname"`
	OS            string     `json:"os"`
	Kernel        string     `json:"kernel"`
	Arch          string     `json:"arch"`
	CPUModel      string     `json:"cpu_model"`
	CPUs          int        `json:"cpus"`
	Memory        int64      `json:"memory"`
	Swap          int64      `json:"swap"`
	SwapUsed      int64      `json:"swap_used"`
	Disk          int64      `json:"disk"`
	DiskUsed      int64      `json:"disk_used"`
	Uptime        int64      `json:"uptime"` // seconds
	Load          [3]float64 `json:"load"`   // 1, 5 and 15 minute averages
	Docker        string     `json:"docker"`
	StorageDriver string     `json:"storage_driver"`
	Containers    int        `json:"containers"`
	Images        int        `json:"images"`
	Panel         string     `json:"panel"`
	Caddy         string     `json:"caddy"`
	Railpack      string     `json:"railpack"`
	PublicIP      string     `json:"public_ip"`
	PanelDomain   string     `json:"panel_domain"`
	BaseDomain    string     `json:"base_domain"`
}

// GET /api/system
func (a *App) handleSystem(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	writeJSON(w, a.systemInfo(ctx))
}

func (a *App) systemInfo(ctx context.Context) systemInfo {
	s := systemInfo{PublicIP: a.cfg.PublicIP, PanelDomain: a.setting("panel_domain"), BaseDomain: a.setting("base_domain")}
	var info, panel, caddy, railpack string
	var wg sync.WaitGroup
	run := func(dst *string, name string, args ...string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if name == "docker" {
				*dst, _ = docker(ctx, args...)
			} else if out, err := exec.CommandContext(ctx, name, args...).Output(); err == nil {
				*dst = string(out)
			}
		}()
	}
	run(&info, "docker", "info", "--format", "{{json .}}")
	run(&panel, "docker", "inspect", "-f", `{{index .Config.Labels "org.opencontainers.image.version"}}`, "ossr-panel")
	run(&caddy, "docker", "exec", "ossr-caddy", "caddy", "version")
	run(&railpack, "railpack", "--version")
	wg.Wait()

	applyDockerInfo(&s, info)
	s.Panel = strings.TrimSpace(panel)
	s.Caddy = firstField(caddy)
	s.Railpack = lastField(railpack)

	proc := a.cfg.HostProc
	if proc != "" {
		s.CPUs = max(s.CPUs, hostCPUs(proc))
		s.CPUModel = cpuModel(readText(filepath.Join(proc, "cpuinfo")))
		total, free := swap(readText(filepath.Join(proc, "meminfo")))
		s.Swap, s.SwapUsed = total, total-free
		s.Uptime = uptime(readText(filepath.Join(proc, "uptime")))
		s.Load = loadAvg(readText(filepath.Join(proc, "loadavg")))
		if _, mem := hostMem(proc); mem > 0 {
			s.Memory = mem
		}
	}
	// Docker's answers win; the host's own files fill in when Docker cannot answer.
	if s.Hostname == "" {
		s.Hostname = strings.TrimSpace(readText(filepath.Join(a.cfg.HostRoot, "etc/hostname")))
	}
	if s.OS == "" {
		s.OS = osName(readText(filepath.Join(a.cfg.HostRoot, "etc/os-release")))
	}
	if s.Kernel == "" && proc != "" {
		s.Kernel = strings.TrimSpace(readText(filepath.Join(proc, "sys/kernel/osrelease")))
	}
	if s.Arch == "" {
		s.Arch = runtime.GOARCH
	}
	s.Disk, s.DiskUsed = diskUsage(a.cfg.HostRoot)
	return s
}

// applyDockerInfo fills what `docker info` knows: the host's OS, kernel, CPU count and Docker itself.
func applyDockerInfo(s *systemInfo, raw string) {
	var d struct {
		Name, OperatingSystem, KernelVersion, Architecture, ServerVersion, Driver string
		NCPU, Containers, Images                                                  int
		MemTotal                                                                  int64
	}
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &d) != nil {
		return
	}
	s.Hostname, s.OS, s.Kernel, s.Arch = d.Name, d.OperatingSystem, d.KernelVersion, d.Architecture
	s.Docker, s.StorageDriver, s.CPUs, s.Containers, s.Images, s.Memory = d.ServerVersion, d.Driver, d.NCPU, d.Containers, d.Images, d.MemTotal
}

// cpuModel reads the processor name from /proc/cpuinfo. ARM boards often have no model name.
func cpuModel(cpuinfo string) string {
	for _, key := range []string{"model name", "Hardware", "Model"} {
		for _, line := range strings.Split(cpuinfo, "\n") {
			k, v, ok := strings.Cut(line, ":")
			if ok && strings.TrimSpace(k) == key && strings.TrimSpace(v) != "" {
				return strings.Join(strings.Fields(v), " ")
			}
		}
	}
	return ""
}

// osName reads PRETTY_NAME from /etc/os-release, like "Ubuntu 22.04.4 LTS".
func osName(osRelease string) string {
	for _, line := range strings.Split(osRelease, "\n") {
		if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

// swap returns total and free swap in bytes from /proc/meminfo.
func swap(meminfo string) (total, free int64) {
	for _, line := range strings.Split(meminfo, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.ParseInt(f[1], 10, 64)
		switch f[0] {
		case "SwapTotal:":
			total = n * 1024
		case "SwapFree:":
			free = n * 1024
		}
	}
	return total, free
}

// uptime returns whole seconds since boot from /proc/uptime.
func uptime(text string) int64 {
	f := strings.Fields(text)
	if len(f) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(f[0], 64)
	return int64(v)
}

// loadAvg returns the 1, 5 and 15 minute load averages from /proc/loadavg.
func loadAvg(text string) [3]float64 {
	var out [3]float64
	f := strings.Fields(text)
	for i := 0; i < 3 && i < len(f); i++ {
		out[i], _ = strconv.ParseFloat(f[i], 64)
	}
	return out
}

func readText(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

// firstField turns "v2.8.4 h1:abc=" into "v2.8.4".
func firstField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return ""
}

// lastField turns "railpack version 0.43.0" into "0.43.0".
func lastField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[len(f)-1]
	}
	return ""
}
