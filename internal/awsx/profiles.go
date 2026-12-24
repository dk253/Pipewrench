package awsx

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Profile is a named profile from the AWS config file. Only non-secret
// settings are read, and only from ~/.aws/config (never the credentials file).
type Profile struct {
	Name   string `json:"name"`
	Region string `json:"region,omitempty"`
	SSO    bool   `json:"sso"`
}

// ConfigPath is the AWS shared config file (AWS_CONFIG_FILE or ~/.aws/config).
func ConfigPath() string {
	if p := os.Getenv("AWS_CONFIG_FILE"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".aws", "config")
}

// Profiles lists the profiles in the AWS config file.
func Profiles() []Profile {
	f, err := os.Open(ConfigPath())
	if err != nil {
		return nil
	}
	defer f.Close() //nolint:errcheck // read-only
	return parseProfiles(bufio.NewScanner(f))
}

func parseProfiles(sc *bufio.Scanner) []Profile {
	var out []Profile
	var cur *Profile
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			cur = nil
			sec := strings.TrimSpace(line[1 : len(line)-1])
			name := ""
			switch {
			case sec == "default":
				name = "default"
			case strings.HasPrefix(sec, "profile "):
				name = strings.TrimSpace(strings.TrimPrefix(sec, "profile "))
			}
			if name != "" {
				out = append(out, Profile{Name: name})
				cur = &out[len(out)-1]
			}
			continue
		}
		if cur == nil {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "region":
			cur.Region = v
		case "sso_session", "sso_start_url":
			cur.SSO = true
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
