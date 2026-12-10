//go:build windows

package main

import (
	"bytes"
	"io"
	"os"
	"sync"
)

const maxLogSize = 128 * 1024

type boundedLog struct {
	file *os.File
	mu   sync.Mutex
	size int64
}

func openBoundedLog(path string) (*boundedLog, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	size, err := f.Seek(0, io.SeekEnd)
	w := &boundedLog{file: f, size: size}
	if err == nil && size > maxLogSize {
		err = w.keepTail(maxLogSize / 2)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return w, nil
}

// Keep complete recent lines in the same file, across hours and restarts.
func (w *boundedLog) keepTail(budget int64) error {
	budget = min(budget, w.size)
	tail := make([]byte, budget)
	if budget > 0 {
		if _, err := w.file.ReadAt(tail, w.size-budget); err != nil {
			return err
		}
		if budget < w.size {
			end := bytes.IndexByte(tail, '\n')
			if end < 0 {
				tail = nil
			} else {
				tail = tail[end+1:]
			}
		}
	}
	if _, err := w.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	n, err := w.file.Write(tail)
	if err != nil {
		return err
	}
	w.size = int64(n)
	return w.file.Truncate(w.size)
}

func (w *boundedLog) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	original := len(p)
	if len(p) > maxLogSize {
		p = p[len(p)-maxLogSize:]
	}
	if w.size+int64(len(p)) > maxLogSize {
		if err := w.keepTail(min(maxLogSize/2, maxLogSize-int64(len(p)))); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	if err != nil {
		return n, err
	}
	return original, nil
}
