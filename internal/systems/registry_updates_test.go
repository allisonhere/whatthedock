package systems

import (
	"strings"
	"testing"
)

func TestDockerConfigLoginUsesOnlyMatchingRegistry(t *testing.T) {
	login := func(host string) (string, string, bool) {
		return dockerConfigLogin(host, func(helper, key string) []byte {
			if helper == "" {
				return []byte(`{"auths":{"other.example":{"auth":"b3RoZXI6c2VjcmV0"}},"credHelpers":{"registry.example:5000":"pass"}}`)
			}
			if helper != "pass" || key != "registry.example:5000" {
				t.Fatalf("wrong helper selection: %q %q", helper, key)
			}
			return []byte(`{"Username":"user","Secret":"token"}`)
		})
	}
	if user, pass, ok := login("registry.example:5000"); !ok || user != "user" || pass != "token" {
		t.Fatal("registry helper did not resolve")
	}
	if _, _, ok := login("registry.example"); ok {
		t.Fatal("credential shared with a different registry port")
	}
	if _, _, ok := dockerConfigLogin("host", func(helper, _ string) []byte {
		if helper != "" {
			t.Fatal("untrusted helper executed")
		}
		return []byte(`{"credsStore":"` + strings.Repeat("../", 2) + `pass"}`)
	}); ok {
		t.Fatal("invalid helper resolved")
	}
}
