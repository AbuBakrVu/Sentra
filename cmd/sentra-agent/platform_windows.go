package main

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"sentra/internal/agent"
)

const platformUsage = "Служба Windows: service\n"
const serviceName = "SentraAgent"

const (
	serviceWin32OwnProcess = 0x10
	serviceStopped         = 1
	serviceStartPending    = 2
	serviceStopPending     = 3
	serviceRunning         = 4
	serviceControlStop     = 1
	serviceControlShutdown = 5
	serviceAcceptStop      = 1
	serviceAcceptShutdown  = 4
)

var (
	advapi    = syscall.NewLazyDLL("advapi32.dll")
	dispatch  = advapi.NewProc("StartServiceCtrlDispatcherW")
	register  = advapi.NewProc("RegisterServiceCtrlHandlerExW")
	setStatus = advapi.NewProc("SetServiceStatus")
)

type serviceEntry struct {
	name *uint16
	main uintptr
}

type serviceStatus struct {
	serviceType, state, accepted, exitCode, serviceExitCode, checkpoint, waitHint uint32
}

func defaultConfigPath() string {
	root := os.Getenv("ProgramFiles")
	if root == "" {
		root = `C:\Program Files`
	}
	return filepath.Join(root, "Sentra", "Agent", "agent.json")
}

func platformCommand(cmd, configPath string) bool {
	if cmd != "service" {
		return false
	}
	name, _ := syscall.UTF16PtrFromString(serviceName)
	var mode sync.Mutex
	var result error
	entry := syscall.NewCallback(func(_, _ uintptr) uintptr {
		mode.Lock()
		result = runService(name, configPath)
		mode.Unlock()
		return 0
	})
	table := [2]serviceEntry{{name, entry}, {}}
	ok, _, err := dispatch.Call(uintptr(unsafe.Pointer(&table[0])))
	runtime.KeepAlive(table)
	if ok == 0 {
		log.Fatalf("не удалось запустить службу %s: %v", serviceName, err)
	}
	mode.Lock()
	defer mode.Unlock()
	if result != nil {
		log.Fatal(result)
	}
	return true
}

func runService(name *uint16, configPath string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handler := syscall.NewCallback(func(control, _, _, _ uintptr) uintptr {
		if control == serviceControlStop || control == serviceControlShutdown {
			cancel()
		}
		return 0
	})
	handle, _, err := register.Call(uintptr(unsafe.Pointer(name)), handler, 0)
	if handle == 0 {
		return err
	}
	status := func(state, accepted, code, wait uint32) {
		s := serviceStatus{serviceType: serviceWin32OwnProcess, state: state, accepted: accepted, exitCode: code, waitHint: wait}
		if wait != 0 {
			s.checkpoint = 1
		}
		setStatus.Call(handle, uintptr(unsafe.Pointer(&s)))
	}
	status(serviceStartPending, 0, 0, 10000)
	cfg, err := agent.LoadConfig(configPath)
	if err != nil {
		status(serviceStopped, 0, 13, 0) // ERROR_INVALID_DATA
		return err
	}
	if f, openErr := os.OpenFile(filepath.Join(filepath.Dir(configPath), "agent.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); openErr == nil {
		defer f.Close()
		log.SetOutput(f)
		defer log.SetOutput(io.Discard)
	}
	result := make(chan error, 1)
	go func() { result <- agent.Run(ctx, cfg, version, configPath) }()
	status(serviceRunning, serviceAcceptStop|serviceAcceptShutdown, 0, 0)
	select {
	case err = <-result:
	case <-ctx.Done():
		status(serviceStopPending, 0, 0, 10000)
		err = <-result
	}
	if err != nil {
		log.Print(err)
		status(serviceStopped, 0, 1067, 0) // ERROR_PROCESS_ABORTED
	} else {
		status(serviceStopped, 0, 0, 0)
	}
	return err
}
