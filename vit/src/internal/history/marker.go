package history

import (
	"os"
	"time"

	"vit/internal/fsutil"
)

// Sites lists the sites that recorded entries in the repo's history.
func Sites(repoPath string) ([]string, error) {
	entries, err := readDirRetry(fsutil.PathOS(repoPath, ".vit", dirName))
	if fsutil.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sites []string
	for _, e := range entries {
		if e.IsDir() {
			sites = append(sites, e.Name())
		}
	}
	return sites, nil
}

// Stamps returns the time of the marker of each of sites (Sites): the marker moves with every outcome
// recorded, so two different stamps tell a watcher that something was recorded meanwhile, without reading
// the streams. Each marker is opened, not only stated: NFS revalidates the attributes of a file it opens.
func Stamps(repoPath string, sites []string) (map[string]time.Time, error) {
	base := fsutil.PathOS(repoPath, ".vit", dirName)
	stamps := map[string]time.Time{}
	for _, site := range sites {
		stamp, err := markerTime(fsutil.PathOS(base, site, markerName))
		if fsutil.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		stamps[site] = stamp
	}
	return stamps, nil
}

// -- FILE LOCAL -------------------------------------------------------------

const markerName = "changed"

// touchMarker moves the marker of the site of an outcome just recorded, created if missing. Best effort: a
// watcher also reads the streams now and then.
func touchMarker(repoPath, siteUID string) {
	path := fsutil.PathOS(repoPath, ".vit", dirName, siteKey(siteUID), markerName)
	now := time.Now()
	err := os.Chtimes(path, now, now)
	if fsutil.IsNotExist(err) {
		if f, cerr := os.Create(path); cerr == nil {
			_ = f.Close()
		}
	}
}

func markerTime(path string) (time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime(), nil
}
