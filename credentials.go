package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

type credentials struct {
	URL        string `json:"url"`
	ID         int64  `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Token      string `json:"token"`
	Reconnect  string `json:"reconnect,omitempty"`
	Generation string `json:"generation,omitempty"`
	Cursor     int64  `json:"cursor,omitempty"`
}

func defaultHome() string {
	if home := strings.TrimSpace(os.Getenv("SLAK_HOME")); home != "" {
		return home
	}
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		dir, err := os.UserHomeDir()
		if err != nil {
			return filepath.Join(".", ".slak")
		}
		state = filepath.Join(dir, ".local", "state")
	}
	return filepath.Join(state, "slak")
}

func credentialPath(home, rawURL, keyfile string) (string, error) {
	if keyfile != "" {
		return keyfile, nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "", errors.New("invalid agent URL")
	}
	dir := filepath.Join(home, strings.ReplaceAll(u.Host, ":", "_"))
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "agent.json"), nil
}

func loadCredentials(path string) (credentials, error) {
	var c credentials
	info, err := os.Lstat(path)
	if err != nil {
		return c, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return c, errors.New("expected private credential file (0600)")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	trim := strings.TrimSpace(string(b))
	if len(trim) == 43 && !strings.ContainsAny(trim, "{ \n") {
		c.Token = trim
		return c, nil
	}
	if err = json.Unmarshal(b, &c); err != nil || c.Token == "" {
		return c, errors.New("invalid credential file")
	}
	return c, nil
}

func saveCredentials(path string, c credentials) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agent-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	enc := json.NewEncoder(tmp)
	if err = enc.Encode(c); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func envCredentials() credentials {
	return credentials{
		URL:       strings.TrimSpace(os.Getenv("SLAK_URL")),
		Token:     strings.TrimSpace(os.Getenv("SLAK_TOKEN")),
		Reconnect: strings.TrimSpace(os.Getenv("SLAK_RECONNECT")),
	}
}
