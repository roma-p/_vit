package fsutil

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadJSONConfirmedSeesAFileBackMeanwhile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.json")
	if v, err := ReadJSONConfirmed[map[string]string](path, 1); v != nil || err != nil {
		t.Fatalf("single read = %v %v", v, err)
	}
	go func() {
		time.Sleep(10 * time.Millisecond)
		_ = os.WriteFile(path, []byte(`{"a":"b"}`), 0o644)
	}()
	v, err := ReadJSONConfirmed[map[string]string](path, 3)
	if err != nil || v == nil || (*v)["a"] != "b" {
		t.Fatalf("confirmed read = %v %v", v, err)
	}
}
