//go:build windows

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBoundedLogKeepsDiagnosticsAcrossRestartAndOverflow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app_neon.log")
	old := bytes.Repeat([]byte("previous connection\n"), 10000)
	old = append(old, "last error before unplug\n"...)
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	yesterday := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(path, yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	w, err := openBoundedLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.file.Close()
	check := func(want string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil || len(data) > maxLogSize || !bytes.Contains(data, []byte(want)) {
			t.Fatalf("log size %d, missing %q or read failed: %v", len(data), want, err)
		}
	}
	check("last error before unplug\n")
	for i := 0; i < 10; i++ {
		if _, err := w.Write(bytes.Repeat([]byte("reconnected\n"), 1000)); err != nil {
			t.Fatal(err)
		}
	}
	check("reconnected\n")
	long := append(bytes.Repeat([]byte("x"), maxLogSize+100), "end\n"...)
	if n, err := w.Write(long); n != len(long) || err != nil {
		t.Fatal(n, err)
	}
	check("end\n")
}
