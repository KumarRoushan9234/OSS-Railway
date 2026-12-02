package main

import (
	"context"
	"testing"
)

func TestSystemParsers(t *testing.T) {
	if got := cpuModel("processor\t: 0\nmodel name\t: AMD EPYC  7763 64-Core Processor\n"); got != "AMD EPYC 7763 64-Core Processor" {
		t.Errorf("x86 cpu model: %q", got)
	}
	if got := cpuModel("processor\t: 0\nBogoMIPS\t: 48.00\nModel\t: Raspberry Pi 4 Model B Rev 1.4\n"); got != "Raspberry Pi 4 Model B Rev 1.4" {
		t.Errorf("arm board model: %q", got)
	}
	if got := cpuModel("processor\t: 0\n"); got != "" {
		t.Errorf("no model: %q", got)
	}
	if total, free := swap("MemTotal: 100 kB\nSwapTotal:       2097148 kB\nSwapFree:        1048574 kB\n"); total != 2097148*1024 || free != 1048574*1024 {
		t.Errorf("swap: %d %d", total, free)
	}
	if got := uptime("356512.33 1376010.10\n"); got != 356512 {
		t.Errorf("uptime: %d", got)
	}
	if got := loadAvg("0.52 0.31 0.12 2/541 12345\n"); got != [3]float64{0.52, 0.31, 0.12} {
		t.Errorf("load: %v", got)
	}
	if got := loadAvg(""); got != [3]float64{} {
		t.Errorf("empty load: %v", got)
	}
	if got := osName("NAME=\"Ubuntu\"\nPRETTY_NAME=\"Ubuntu 22.04.4 LTS\"\nID=ubuntu\n"); got != "Ubuntu 22.04.4 LTS" {
		t.Errorf("os name: %q", got)
	}
	if osName("ID=alpine\n") != "" {
		t.Error("no pretty name should be empty")
	}
	if firstField("v2.8.4 h1:abc=\n") != "v2.8.4" || lastField("railpack version 0.43.0\n") != "0.43.0" || firstField("") != "" {
		t.Error("version fields")
	}
}

func TestApplyDockerInfo(t *testing.T) {
	var s systemInfo
	applyDockerInfo(&s, `{"Name":"vm1","OperatingSystem":"Ubuntu 22.04.4 LTS","KernelVersion":"6.5.0-1025-azure","Architecture":"x86_64","ServerVersion":"27.3.1","Driver":"overlay2","NCPU":2,"Containers":14,"Images":30,"MemTotal":8331677696}`+"\n")
	want := systemInfo{Hostname: "vm1", OS: "Ubuntu 22.04.4 LTS", Kernel: "6.5.0-1025-azure", Arch: "x86_64", Docker: "27.3.1", StorageDriver: "overlay2", CPUs: 2, Containers: 14, Images: 30, Memory: 8331677696}
	if s != want {
		t.Errorf("got %+v", s)
	}
	applyDockerInfo(&s, "Cannot connect to the Docker daemon")
	if s != want {
		t.Error("an error from docker must not clear what is known")
	}
}

func TestTunnelAddressResolves(t *testing.T) {
	if !resolves(context.Background(), "https://localhost") {
		t.Error("localhost must resolve")
	}
	if resolves(context.Background(), "https://not-yet.invalid") {
		t.Error(".invalid never resolves, so the address must not be shown as ready")
	}
}
