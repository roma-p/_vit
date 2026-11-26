package fsutil

import (
	"os"
	"sync"
	"time"
)

var serverOffsets sync.Map // dir -> time.Duration, server clock minus local clock

var probeServerTime = probeServerTimeDefault

func probeServerTimeDefault(dir string) (time.Time, error) {
	probe := PathOS(dir, ".now-"+GenerateUID(8))
	if err := os.Mkdir(probe, 0o755); err != nil {
		return time.Time{}, err
	}
	defer os.Remove(probe)
	info, err := os.Stat(probe)
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime(), nil
}

// NowAt returns the clock of the server holding dir: probed once per process and directory, then the
// local clock plus that offset.
func NowAt(dir string) time.Time {
	if off, ok := serverOffsets.Load(dir); ok {
		return time.Now().Add(off.(time.Duration))
	}
	local := time.Now()
	server, err := probeServerTime(dir)
	if err != nil {
		return local
	}
	serverOffsets.Store(dir, server.Sub(local))
	return server
}

func IsStaleAt(path string, now time.Time, d time.Duration) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	return now.Sub(info.ModTime()) > d, nil
}
