package vulnscan

import (
	"os"
	"path/filepath"
	"testing"
)

// feed writes a real trivy stderr capture through the progress reader in
// small chunks, as a pipe would deliver it, and returns every update.
func feed(t *testing.T, name string, chunk int) []Progress {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var got []Progress
	p := newTrivyProgress(Target{Ref: "nginx:alpine", Source: SourceDaemon}, func(u Progress) { got = append(got, u) })
	for len(data) > 0 {
		n := min(chunk, len(data))
		if _, err := p.Write(data[:n]); err != nil {
			t.Fatal(err)
		}
		data = data[n:]
	}
	return got
}

func TestProgressFromARealDatabaseDownload(t *testing.T) {
	for _, chunk := range []int{7, 64, 4096} {
		got := feed(t, "trivy-stderr-db-download.txt", chunk)
		if got[0].Stage != StagePreparing || got[0].Ref != "nginx:alpine" {
			t.Fatalf("chunk %d: first %+v", chunk, got[0])
		}
		var sawPartial, sawFull, layers bool
		stage := StagePreparing
		for _, u := range got {
			if u.Stage < stage {
				t.Fatalf("chunk %d: stage went back %v → %v", chunk, stage, u.Stage)
			}
			stage = u.Stage
			if u.Stage == StageDatabase {
				if u.Label != "the vulnerability database" || !u.Downloaded {
					t.Fatalf("chunk %d: download %+v", chunk, u)
				}
				if f, ok := u.Fraction(); ok && f > 0.05 && f < 0.95 {
					sawPartial = true
				}
				if u.Total > 0 && u.Done == u.Total {
					sawFull = true
				}
				if u.Total > 0 && (u.Total < 140<<20 || u.Total > 160<<20) {
					t.Fatalf("chunk %d: total %d, want about 148 MiB", chunk, u.Total)
				}
			}
			layers = layers || u.Stage == StageLayers
		}
		last := got[len(got)-1]
		// A small chunk sees every stage; one big write only the newest
		// state, which is all the UI needs.
		if chunk < 1024 && (!sawPartial || !sawFull || !layers) {
			t.Fatalf("chunk %d: partial %v full %v layers %v", chunk, sawPartial, sawFull, layers)
		}
		if last.Stage != StageDetecting || last.OS != "alpine 3.24.4" || last.Packages != 72 || !last.Downloaded {
			t.Fatalf("chunk %d: last %+v", chunk, last)
		}
		// Updates are throttled: not one per byte or per bar redraw.
		if len(got) > 260 {
			t.Fatalf("chunk %d: %d updates", chunk, len(got))
		}
	}
}

func TestProgressFromARegistryScanWithoutDownload(t *testing.T) {
	got := feed(t, "trivy-stderr-registry.txt", 32)
	last := got[len(got)-1]
	for _, u := range got {
		if u.Stage == StageDatabase || u.Downloaded {
			t.Fatalf("no download happened: %+v", u)
		}
	}
	if last.Stage != StageDetecting || last.OS != "debian 13.8" || last.Packages != 145 || last.LangFiles != 1 {
		t.Fatalf("last %+v", last)
	}
}

func TestProgressFraction(t *testing.T) {
	if _, ok := (Progress{Stage: StageLayers}).Fraction(); ok {
		t.Fatal("layers have no fraction")
	}
	if f, ok := (Progress{Stage: StageDatabase, Done: 50, Total: 200}).Fraction(); !ok || f != 0.25 {
		t.Fatalf("%v %v", f, ok)
	}
}
