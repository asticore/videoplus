package server

import (
	"context"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/disk"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/logbuf"
)

// Monitor is how the server is doing.
type Monitor struct {
	// CPU is the share in use, from 0 to 1, or -1 where it cannot be read.
	CPU      float64        `json:"cpu"`
	CPUs     int            `json:"cpus"`
	MemTotal int64          `json:"memTotal"` // 0 where it cannot be read
	MemUsed  int64          `json:"memUsed"`
	Folders  []FolderOnDisk `json:"folders"`
	Log      []string       `json:"log"` // the latest lines, oldest first
}

// FolderOnDisk is a library folder and the space on its disk.
type FolderOnDisk struct {
	Library string `json:"library"`
	Path    string `json:"path"`
	Free    int64  `json:"free"`
	Total   int64  `json:"total"` // 0 when the folder cannot be read
}

func (s *Server) monitorRoute() httpx.Route {
	return httpx.Route{Method: "GET", Path: "/api/monitor", Access: httpx.Admin, Summary: "Processor, memory, disk space and the latest log lines", Resp: Monitor{}, Handle: s.handleMonitor}
}

func (s *Server) handleMonitor(w http.ResponseWriter, r *http.Request) error {
	m := Monitor{CPU: cpuUse(r.Context()), CPUs: runtime.NumCPU(), Folders: []FolderOnDisk{}, Log: []string{}}
	m.MemTotal, m.MemUsed = memory()
	if h, ok := s.log.Handler().(*logbuf.Handler); ok {
		m.Log = h.Lines()
	}
	where, args := auth.From(r.Context()).LibraryFilter("l.id")
	rows, err := s.db.QueryContext(r.Context(), `SELECT l.name, p.path FROM libraries l JOIN library_paths p ON p.library_id = l.id AND p.node_id = 1
		WHERE l.owner_id IS NULL AND `+where+` ORDER BY l.name, p.path`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var f FolderOnDisk
		if err := rows.Scan(&f.Library, &f.Path); err != nil {
			return err
		}
		free, ok := disk.Free(f.Path)
		total, ok2 := disk.Total(f.Path)
		if ok && ok2 {
			f.Free, f.Total = free, total
		}
		m.Folders = append(m.Folders, f)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, m)
}

// cpuUse measures the processors over a short moment. Linux only.
func cpuUse(ctx context.Context) float64 {
	read := func() (busy, all float64) {
		raw, err := os.ReadFile("/proc/stat")
		if err != nil {
			return 0, 0
		}
		line, _, _ := strings.Cut(string(raw), "\n")
		f := strings.Fields(line)
		if len(f) < 6 {
			return 0, 0
		}
		for i, v := range f[1:min(len(f), 9)] {
			n, _ := strconv.ParseFloat(v, 64)
			all += n
			if i != 3 && i != 4 { // idle and waiting for disk
				busy += n
			}
		}
		return busy, all
	}
	busy, all := read()
	select {
	case <-ctx.Done():
	case <-time.After(250 * time.Millisecond):
	}
	busy2, all2 := read()
	if all2 <= all {
		return -1
	}
	return max(0, min(1, (busy2-busy)/(all2-all)))
}

// memory returns the total and used bytes of memory. Linux only.
func memory() (total, used int64) {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	var free int64
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.ParseInt(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			total = n << 10
		case "MemAvailable:":
			free = n << 10
		}
	}
	return total, max(0, total-free)
}
