package demo

import (
	"fmt"
	"strings"

	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/files"
)

// OpenContainerFS returns ctr's in-memory filesystem, so the file browser
// works in --demo. It is created and seeded on first use, and changes last
// for the session.
func (p *Provider) OpenContainerFS(ctr domain.Container) files.FS {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.containerFS == nil {
		p.containerFS = map[string]*files.MemFS{}
	}
	if fs, ok := p.containerFS[ctr.ID.ID]; ok {
		return fs
	}
	fs := seedDemoFS(ctr)
	p.containerFS[ctr.ID.ID] = fs
	return fs
}

// seedDemoFS gives a container a small, believable tree: an OS skeleton,
// /config with a few app files, and /data.
func seedDemoFS(ctr domain.Container) *files.MemFS {
	name := ctr.DisplayName()
	app := strings.SplitN(strings.TrimSuffix(name, "-1"), "-", 2)[0]
	fs := files.NewMemFS(name, "/config")
	for _, dir := range []string{"/bin", "/etc", "/tmp", "/usr/local/bin", "/var/log", "/data"} {
		fs.MkdirAll(dir)
	}
	fs.Put("/etc/hostname", []byte(name+"\n"))
	fs.Put("/etc/os-release", []byte("NAME=\"Alpine Linux\"\nVERSION_ID=3.20.3\n"))
	fs.Symlink("/usr/local/bin", "/opt")
	fs.Put("/config/config.xml", []byte(fmt.Sprintf(`<Config>
  <Name>%s</Name>
  <Port>8080</Port>
  <LogLevel>info</LogLevel>
  <UrlBase></UrlBase>
</Config>
`, app)))
	fs.Put("/config/.env", []byte("TZ=Europe/Amsterdam\nPUID=1000\nPGID=1000\n"))
	fs.Put("/config/logs/"+app+".txt", []byte("[Info] Starting "+app+"\n[Info] Listening on :8080\n"))
	fs.Put("/config/"+app+".db", make([]byte, 8<<10))
	fs.Put("/data/README.md", []byte("# Data\n\nPut media here.\n"))
	return fs
}
