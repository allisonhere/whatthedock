package config

import (
	"strings"
	"time"

	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/registry"
)

type ImageUpdateSettings struct {
	Automatic           bool   `json:"automatic,omitempty"`
	Startup             bool   `json:"startup,omitempty"`
	Interval            string `json:"interval,omitempty"`
	RegistryTimeout     string `json:"registryTimeout,omitempty"`
	Concurrency         int    `json:"concurrency,omitempty"`
	CacheLifetime       string `json:"cacheLifetime,omitempty"`
	HealthTimeout       string `json:"healthTimeout,omitempty"`
	DisableAutoRollback bool   `json:"disableAutoRollback,omitempty"`
	Retention           string `json:"retention,omitempty"`
	IgnoredImages       string `json:"ignoredImages,omitempty"`
	IgnoredContainers   string `json:"ignoredContainers,omitempty"`
	IgnoredDigests      string `json:"ignoredDigests,omitempty"`
	// AutoUpdateContainers lists "<system>/<container>" keys (same form as
	// IgnoredContainers) that `whatthedock watch` deploys automatically when
	// an update is found. Deployments use the normal verified path: digest
	// pinning, health verification, and automatic rollback.
	AutoUpdateContainers string `json:"autoUpdateContainers,omitempty"`
}

func updateDuration(value string, fallback, low, high time.Duration) time.Duration {
	duration, err := time.ParseDuration(value)
	if err != nil || duration < low || duration > high {
		return fallback
	}
	return duration
}

func (s ImageUpdateSettings) CheckInterval() time.Duration {
	return updateDuration(s.Interval, 30*time.Minute, time.Minute, 24*time.Hour)
}
func (s ImageUpdateSettings) VerificationTimeout() time.Duration {
	return updateDuration(s.HealthTimeout, time.Minute, 5*time.Second, 10*time.Minute)
}
func (s ImageUpdateSettings) RetentionPeriod() time.Duration {
	return updateDuration(s.Retention, 7*24*time.Hour, time.Hour, 90*24*time.Hour)
}

func (s ImageUpdateSettings) Options() imageupdates.Options {
	concurrency := s.Concurrency
	if concurrency < 1 || concurrency > 32 {
		concurrency = 4
	}
	return imageupdates.Options{
		Concurrency:   concurrency,
		Timeout:       updateDuration(s.RegistryTimeout, 15*time.Second, time.Second, time.Minute),
		CacheLifetime: updateDuration(s.CacheLifetime, 5*time.Minute, 0, time.Hour),
		Policy:        imageupdates.Policy{Images: ignoredImageReferences(s.IgnoredImages), Containers: updatePolicySet(strings.Fields(s.IgnoredContainers)), Digests: updatePolicySet(strings.Fields(s.IgnoredDigests))},
	}
}

func updatePolicySet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	return set
}

func ignoredImageReferences(values string) map[string]bool {
	set := make(map[string]bool)
	for _, value := range strings.Fields(values) {
		ref, err := registry.ParseReference(value)
		if err != nil {
			continue
		}
		referenceEnd := value[strings.LastIndex(value, "/")+1:]
		if strings.ContainsAny(referenceEnd, ":@") {
			set[ref.String()] = true
		} else {
			set[ref.RepositoryName()] = true
		}
	}
	return set
}
