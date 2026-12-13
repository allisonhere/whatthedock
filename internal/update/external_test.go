package update

import "testing"

func TestManagedCommandForPath(t *testing.T) {
	tests := []struct{ exe, want string }{
		{"/usr/bin/whatthedock", "yay -Syu whatthedock-bin (or your package manager)"},
		{"/opt/homebrew/Cellar/whatthedock/0.2.0/bin/whatthedock", "brew upgrade whatthedock"},
		{"/home/linuxbrew/.linuxbrew/Cellar/whatthedock/0.2.0/bin/whatthedock", "brew upgrade whatthedock"},
		{"/usr/local/bin/whatthedock", ""},
		{"/home/allie/.local/bin/whatthedock", ""},
		{"/home/allie/go/bin/whatthedock", ""},
	}
	for _, tt := range tests {
		if got := managedCommandForPath(tt.exe); got != tt.want {
			t.Errorf("managedCommandForPath(%q) = %q, want %q", tt.exe, got, tt.want)
		}
	}
}

func TestBuildTimeManagedCommandWins(t *testing.T) {
	old := UpdatesManagedExternally
	UpdatesManagedExternally = "sudo apt upgrade whatthedock"
	t.Cleanup(func() { UpdatesManagedExternally = old })
	if got := ManagedUpdateCommand(); got != "sudo apt upgrade whatthedock" {
		t.Fatalf("ManagedUpdateCommand() = %q", got)
	}
}
