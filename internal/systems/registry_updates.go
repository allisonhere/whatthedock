package systems

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/allisonhere/whatthedock/internal/config"
)

const registryCredentialLimit = 1 << 20

var helperName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func imageUpdateLogin(system config.System, localSocket bool) func(context.Context, string) (string, string, bool) {
	return func(ctx context.Context, host string) (string, string, bool) {
		if system.Kind == "ssh" {
			return dockerConfigLogin(host, func(helper, key string) []byte {
				script := `head -c 1048577 "${DOCKER_CONFIG:-$HOME/.docker}/config.json" 2>/dev/null`
				input := ""
				if helper != "" {
					script = "docker-credential-" + helper + " get 2>/dev/null | head -c 1048577"
					input = key + "\n"
				}
				out, _ := RemoteExec(ctx, system, script, input)
				return out
			})
		}
		if !localSocket {
			return "", "", false
		}
		if user, pass, ok := RegistryLoginFor(host); ok {
			return user, pass, true
		}
		return dockerConfigLogin(host, func(helper, key string) []byte {
			if helper != "" {
				cmd := exec.CommandContext(ctx, "docker-credential-"+helper, "get")
				cmd.Stdin = strings.NewReader(key + "\n")
				var out boundedCredentialOutput
				cmd.Stdout = &out
				if cmd.Run() == nil {
					return out.Bytes()
				}
				return nil
			}
			dir := os.Getenv("DOCKER_CONFIG")
			if dir == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return nil
				}
				dir = filepath.Join(home, ".docker")
			}
			file, err := os.Open(filepath.Join(dir, "config.json"))
			if err != nil {
				return nil
			}
			defer file.Close()
			out, _ := io.ReadAll(io.LimitReader(file, registryCredentialLimit+1))
			return out
		})
	}
}

type boundedCredentialOutput struct{ bytes.Buffer }

func (b *boundedCredentialOutput) Write(data []byte) (int, error) {
	if b.Len()+len(data) > registryCredentialLimit {
		return 0, io.ErrShortWrite
	}
	return b.Buffer.Write(data)
}

func dockerConfigLogin(host string, read func(helper, key string) []byte) (string, string, bool) {
	keys := []string{host, "https://" + host}
	if host == "docker.io" {
		keys = []string{"https://index.docker.io/v1/", host, "registry-1.docker.io"}
	}
	var cfg struct {
		Auths       map[string]struct{ Auth string }
		CredHelpers map[string]string
		CredsStore  string
	}
	data := read("", "")
	if len(data) > registryCredentialLimit || json.Unmarshal(data, &cfg) != nil {
		return "", "", false
	}
	for _, key := range keys {
		if helper := cfg.CredHelpers[key]; helper != "" {
			return readRegistryHelper(read, helper, key)
		}
	}
	if cfg.CredsStore != "" {
		return readRegistryHelper(read, cfg.CredsStore, keys[0])
	}
	for _, key := range keys {
		raw, err := base64.StdEncoding.DecodeString(cfg.Auths[key].Auth)
		if err == nil {
			if user, pass, ok := strings.Cut(string(raw), ":"); ok && user != "" {
				return user, pass, true
			}
		}
	}
	return "", "", false
}

func readRegistryHelper(read func(string, string) []byte, helper, key string) (string, string, bool) {
	if !helperName.MatchString(helper) {
		return "", "", false
	}
	var value struct{ Username, Secret string }
	data := read(helper, key)
	if len(data) > registryCredentialLimit || json.Unmarshal(data, &value) != nil || value.Username == "" || value.Username == "<token>" {
		return "", "", false
	}
	return value.Username, value.Secret, true
}
