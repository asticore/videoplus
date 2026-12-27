package main

import (
	"context"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/svc"

	"github.com/asticore/videoplus/internal/config"
)

const maxLog = 10 << 20

type service struct {
	start func(context.Context) error
	err   error
}

// serveAsService runs the server under the Windows service manager. It reports
// false when the program was started by a person.
func serveAsService(start func(context.Context) error) (bool, error) {
	if is, err := svc.IsWindowsService(); err != nil || !is {
		return false, err
	}
	s := &service{start: start}
	if err := svc.Run("VideoPlus", s); err != nil {
		return true, err
	}
	return true, s.err
}

// Execute is called by Windows and runs until the service is stopped.
func (s *service) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	logToFile()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.start(ctx) }()
	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- running
	for {
		select {
		case s.err = <-done:
			if s.err != nil {
				// Windows only restarts a service that reports a failure.
				os.Stderr.WriteString("Video Plus stopped: " + s.err.Error() + "\n")
				return true, 1
			}
			return false, 0
		case r := <-requests:
			switch r.Cmd {
			case svc.Interrogate:
				status <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: 20000}
				cancel()
			}
		}
	}
}

// logToFile sends messages to a file, because a service has no window. One
// older file is kept.
func logToFile() {
	cfg, err := config.Parse(nil)
	if err != nil || os.MkdirAll(cfg.DataDir, 0o700) != nil {
		return
	}
	name := filepath.Join(cfg.DataDir, "videoplus.log")
	if info, err := os.Stat(name); err == nil && info.Size() > maxLog {
		_ = os.Rename(name, name+".old")
	}
	if f, err := os.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		os.Stderr = f
	}
}
