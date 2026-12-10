package fsutil

import (
	"os"
	"sync"
	"time"
)

var serverOffsets sync.Map // dir or device -> time.Duration, server clock minus local clock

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

// ServerNow measures the clock of the server holding dir now, with a probe and without the offset kept:
// no file this process wrote there before can be later. It stamps a baseline that files just written
// must not pass; an estimate from the offset may lag by the latency of the read that measured it.
func ServerNow(dir string) time.Time {
	server, err := probeServerTime(dir)
	if err != nil {
		return NowAt(dir)
	}
	return server
}

// NowAt returns the clock of the server holding dir: probed once per process and filesystem (per
// directory where the filesystem cannot be told), then the local clock plus that offset.
func NowAt(dir string) time.Time {
	if info, err := os.Lstat(dir); err == nil {
		if dev, ok := deviceOf(info); ok {
			return nowKeyed(dir, dev)
		}
	}
	return nowKeyed(dir, dir)
}

// ServerTimeOf returns the modification time the server gave a file just written, and keeps the offset
// of its clock for NowOn on that filesystem.
func ServerTimeOf(info os.FileInfo) time.Time {
	t := info.ModTime()
	if dev, ok := deviceOf(info); ok {
		serverOffsets.Store(dev, t.Sub(time.Now()))
	}
	return t
}

// NowOn is NowAt probed once per filesystem: on is any entry of dir.
func NowOn(dir string, on os.FileInfo) time.Time {
	if dev, ok := deviceOf(on); ok {
		return nowKeyed(dir, dev)
	}
	return NowAt(dir)
}

func nowKeyed(dir string, key any) time.Time {
	if off, ok := serverOffsets.Load(key); ok {
		return time.Now().Add(off.(time.Duration))
	}
	local := time.Now()
	server, err := probeServerTime(dir)
	if err != nil {
		return local
	}
	serverOffsets.Store(key, server.Sub(local))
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
