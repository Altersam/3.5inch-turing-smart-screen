//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

type usageWindows struct {
	Five, Week     int
	FiveOK, WeekOK bool
}

func usagePercent(n float64) int {
	if n < 0 {
		return 0
	}
	if n > 100 {
		return 100
	}
	return int(n + 0.5)
}

func findCodex() (string, error) {
	if p, err := exec.LookPath("codex.exe"); err == nil {
		return p, nil
	}
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return "", errors.New("Codex executable not found")
	}
	paths, _ := filepath.Glob(filepath.Join(base, "OpenAI", "Codex", "bin", "*", "codex.exe"))
	var newest time.Time
	var selected string
	for _, p := range paths {
		if s, err := os.Stat(p); err == nil && (selected == "" || s.ModTime().After(newest)) {
			selected, newest = p, s.ModTime()
		}
	}
	if selected == "" {
		return "", errors.New("Codex executable not found")
	}
	return selected, nil
}

type codexWindow struct {
	UsedPercent        *float64 `json:"usedPercent"`
	WindowDurationMins *int     `json:"windowDurationMins"`
}

type codexBucket struct {
	Primary   *codexWindow `json:"primary"`
	Secondary *codexWindow `json:"secondary"`
}

func codexUsage(data json.RawMessage) (usageWindows, error) {
	var result struct {
		RateLimits          *codexBucket           `json:"rateLimits"`
		RateLimitsByLimitID map[string]codexBucket `json:"rateLimitsByLimitId"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return usageWindows{}, errors.New("invalid Codex usage response")
	}
	bucket := result.RateLimits
	if b, ok := result.RateLimitsByLimitID["codex"]; ok {
		bucket = &b
	}
	var usage usageWindows
	if bucket != nil {
		for _, w := range []*codexWindow{bucket.Primary, bucket.Secondary} {
			if w == nil || w.UsedPercent == nil || w.WindowDurationMins == nil {
				continue
			}
			switch *w.WindowDurationMins {
			case 300:
				usage.Five, usage.FiveOK = usagePercent(*w.UsedPercent), true
			case 10080:
				usage.Week, usage.WeekOK = usagePercent(*w.UsedPercent), true
			}
		}
	}
	if !usage.FiveOK && !usage.WeekOK {
		return usageWindows{}, errors.New("Codex usage windows unavailable")
	}
	return usage, nil
}

type rpcResponse struct {
	ID     *int            `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func waitRPC(dec *json.Decoder, id int) (json.RawMessage, error) {
	for {
		var msg rpcResponse
		if err := dec.Decode(&msg); err != nil {
			return nil, fmt.Errorf("Codex app-server: %w", err)
		}
		if msg.ID == nil || *msg.ID != id {
			continue
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("Codex app-server: %s", msg.Error.Message)
		}
		return msg.Result, nil
	}
}

func readCodexUsage() (usageWindows, error) {
	exe, err := findCodex()
	if err != nil {
		return usageWindows{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, exe, "app-server")
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	in, err := c.StdinPipe()
	if err != nil {
		return usageWindows{}, err
	}
	out, err := c.StdoutPipe()
	if err != nil {
		return usageWindows{}, err
	}
	if err := c.Start(); err != nil {
		return usageWindows{}, err
	}
	defer func() {
		_ = in.Close()
		_ = c.Process.Kill()
		_ = c.Wait()
	}()
	enc, dec := json.NewEncoder(in), json.NewDecoder(out)
	if err := enc.Encode(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{
		"clientInfo": map[string]string{"name": "turing_screen", "version": "1.0"},
	}}); err != nil {
		return usageWindows{}, err
	}
	if _, err := waitRPC(dec, 1); err != nil {
		return usageWindows{}, err
	}
	if err := enc.Encode(map[string]any{"method": "initialized", "params": map[string]any{}}); err != nil {
		return usageWindows{}, err
	}
	if err := enc.Encode(map[string]any{"id": 2, "method": "account/rateLimits/read"}); err != nil {
		return usageWindows{}, err
	}
	data, err := waitRPC(dec, 2)
	if err != nil {
		return usageWindows{}, err
	}
	return codexUsage(data)
}

func providerUsageLoop(name string, read func() (usageWindows, error), set func(*stats, usageWindows)) {
	update := func() {
		value, err := read()
		if err != nil {
			logf("usage-"+name, "%s usage: %v", name, err)
		}
		writeStats(func(s *stats) { set(s, value) })
	}
	displayOnline.sample(5*time.Minute, update)
}
