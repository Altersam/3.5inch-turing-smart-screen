//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ZCode (GLM Coding Plan) quota, read exactly the way Orca reads it:
// GET {base}/api/monitor/usage/quota/limit with the plan API key.
// The key is never stored by this program: it is read on every request from
// the ZCode CLI provider config, so nothing secret is written to disk or logs.

const (
	zcodeQuotaPath  = "/api/monitor/usage/quota/limit"
	zcodeBaseZAI    = "https://api.z.ai"
	zcodeBaseBigMod = "https://open.bigmodel.cn"
)

type zcodeLimit struct {
	Type          string  `json:"type"`
	Unit          int     `json:"unit"`
	Number        int     `json:"number"`
	Usage         float64 `json:"usage"`
	CurrentValue  float64 `json:"currentValue"`
	Remaining     float64 `json:"remaining"`
	Percentage    float64 `json:"percentage"`
	NextResetTime int64   `json:"nextResetTime"`
}

type zcodeQuotaResponse struct {
	Code    int    `json:"code"`
	Msg     string `json:"msg"`
	Success bool   `json:"success"`
	Data    struct {
		Limits []zcodeLimit `json:"limits"`
		Level  string       `json:"level"`
	} `json:"data"`
}

type zcodePlanKey struct {
	providerID string
	base       string
	key        string
}

var (
	zcodeKeyMu       sync.Mutex
	zcodePreferredID string
)

func zcodeProviderConfigPath() string {
	if p := strings.TrimSpace(os.Getenv("ZCODE_PROVIDER_CONFIG")); p != "" {
		return p
	}
	return filepath.Join(home(), ".zcode", "v2", "provider_config.json")
}

// zcodePlanKeys lists the coding-plan API keys configured in the ZCode CLI.
func zcodePlanKeys() ([]zcodePlanKey, error) {
	b, err := os.ReadFile(zcodeProviderConfigPath())
	if err != nil {
		return nil, errors.New("ZCode provider config unavailable")
	}
	var cfg struct {
		Config struct {
			ProviderConfigRules struct {
				ProviderRules []struct {
					ProviderID string `json:"providerId"`
					TemplateID string `json:"templateId"`
					Config     struct {
						Access struct {
							Type   string `json:"type"`
							APIKey string `json:"apiKey"`
						} `json:"access"`
					} `json:"config"`
				} `json:"providerRules"`
			} `json:"providerConfigRules"`
		} `json:"config"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return nil, errors.New("ZCode provider config is invalid")
	}
	base := zcodeBaseZAI
	if strings.TrimSpace(os.Getenv("ZCODE_BASE_URL")) != "" {
		base = strings.TrimRight(strings.TrimSpace(os.Getenv("ZCODE_BASE_URL")), "/")
	}
	var keys []zcodePlanKey
	for _, r := range cfg.Config.ProviderConfigRules.ProviderRules {
		key := strings.TrimSpace(r.Config.Access.APIKey)
		if key == "" || strings.ContainsAny(key, "\r\n") {
			continue
		}
		site := base
		if base == zcodeBaseZAI && strings.Contains(strings.ToLower(r.TemplateID+r.ProviderID), "bigmodel") {
			site = zcodeBaseBigMod
		}
		keys = append(keys, zcodePlanKey{providerID: r.ProviderID, base: site, key: key})
	}
	if len(keys) == 0 {
		return nil, errors.New("ZCode plan API key not found")
	}
	return keys, nil
}

func fetchZCodeQuota(k zcodePlanKey) (zcodeQuotaResponse, error) {
	var out zcodeQuotaResponse
	req, err := http.NewRequest("GET", k.base+zcodeQuotaPath, nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+k.key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", version)
	resp, err := remoteClient.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("ZCode usage HTTP=%d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, errors.New("invalid ZCode usage response")
	}
	if !out.Success || len(out.Data.Limits) == 0 {
		return out, fmt.Errorf("ZCode usage rejected (code %d)", out.Code)
	}
	return out, nil
}

// zcodeWindows maps the plan limits onto the 5-hour and weekly windows.
// unit 3 with number 5 is the 5-hour session, unit 6 is the weekly window.
func zcodeWindows(limits []zcodeLimit) usageWindows {
	var u usageWindows
	for _, l := range limits {
		pct := usagePercent(l.Percentage)
		switch {
		case l.Unit == 3 && l.Number <= 6:
			u.Five, u.FiveOK = pct, true
		case l.Unit == 6:
			u.Week, u.WeekOK = pct, true
		}
	}
	return u
}

func readZCodeUsage() (usageWindows, error) {
	keys, err := zcodePlanKeys()
	if err != nil {
		return usageWindows{}, err
	}
	zcodeKeyMu.Lock()
	preferred := zcodePreferredID
	zcodeKeyMu.Unlock()
	ordered := make([]zcodePlanKey, 0, len(keys))
	for _, k := range keys {
		if k.providerID == preferred {
			ordered = append(ordered, k)
		}
	}
	for _, k := range keys {
		if k.providerID != preferred {
			ordered = append(ordered, k)
		}
	}
	var last error
	for _, k := range ordered {
		resp, err := fetchZCodeQuota(k)
		if err != nil {
			last = err
			continue
		}
		usage := zcodeWindows(resp.Data.Limits)
		if !usage.FiveOK && !usage.WeekOK {
			last = errors.New("ZCode usage windows unavailable")
			continue
		}
		zcodeKeyMu.Lock()
		zcodePreferredID = k.providerID
		zcodeKeyMu.Unlock()
		return usage, nil
	}
	if last == nil {
		last = errors.New("ZCode usage unavailable")
	}
	return usageWindows{}, last
}
