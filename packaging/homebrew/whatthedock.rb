# Homebrew formula for the allisonhere/homebrew-tap tap.
# version and every sha256 are filled per release by
# packaging/homebrew/update.sh <tag>; FILL_ME values are placeholders.
class Whatthedock < Formula
  desc "Terminal UI for Docker, Compose and remote hosts"
  homepage "https://github.com/allisonhere/whatthedock"
  version "0.1.40"
  license "MIT"

  on_macos do
    on_intel do
      url "https://github.com/allisonhere/whatthedock/releases/download/v#{version}/whatthedock-v#{version}-darwin-amd64"
      sha256 "FILL_ME_DARWIN_AMD64"
    end
    on_arm do
      url "https://github.com/allisonhere/whatthedock/releases/download/v#{version}/whatthedock-v#{version}-darwin-arm64"
      sha256 "FILL_ME_DARWIN_ARM64"
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/allisonhere/whatthedock/releases/download/v#{version}/whatthedock-v#{version}-linux-amd64"
      sha256 "FILL_ME_LINUX_AMD64"
    end
    on_arm do
      url "https://github.com/allisonhere/whatthedock/releases/download/v#{version}/whatthedock-v#{version}-linux-arm64"
      sha256 "FILL_ME_LINUX_ARM64"
    end
  end

  def install
    # The release asset is a bare binary named whatthedock-v<ver>-<os>-<arch>.
    bin.install Dir["whatthedock-v*"].first => "whatthedock"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/whatthedock --version")
  end
end
