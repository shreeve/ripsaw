# Template: the release workflow renders this file with scripts/homebrew-formula.sh
# and attaches the result to each GitHub release as ripsaw.rb. Do not fill it in by hand.
class Ripsaw < Formula
  desc "Shared CPU budget for builds, tests and AI coding agents"
  homepage "https://github.com/shreeve/ripsaw"
  license "MIT"

  livecheck do
    url :stable
    strategy :github_latest
  end

  on_macos do
    on_arm do
      url "https://github.com/shreeve/ripsaw/releases/download/v@VERSION@/ripsaw-v@VERSION@-osx-arm64.tar.gz"
      sha256 "@SHA256_OSX_ARM64@"
    end
    on_intel do
      url "https://github.com/shreeve/ripsaw/releases/download/v@VERSION@/ripsaw-v@VERSION@-osx-amd64.tar.gz"
      sha256 "@SHA256_OSX_AMD64@"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/shreeve/ripsaw/releases/download/v@VERSION@/ripsaw-v@VERSION@-linux-arm64.tar.gz"
      sha256 "@SHA256_LINUX_ARM64@"
    end
    on_intel do
      url "https://github.com/shreeve/ripsaw/releases/download/v@VERSION@/ripsaw-v@VERSION@-linux-amd64.tar.gz"
      sha256 "@SHA256_LINUX_AMD64@"
    end
  end

  def install
    bin.install "ripsaw"
    doc.install Dir["*.md"], "LICENSE"
    pkgshare.install "contrib"
  end

  def caveats
    <<~EOS
      Update with `brew upgrade ripsaw`, not `ripsaw update`, so Homebrew keeps track of the file.
      A running pool keeps its release until it exits, normally after an idle minute.
      On a Mac, `brew install --cask shreeve/tap/ripsaw-app` brings the app and this command
      together. Use one or the other.
      A Linux user service unit is in #{opt_pkgshare}/contrib/systemd.
    EOS
  end

  test do
    home = testpath/"pool"
    home.mkpath
    home.chmod 0700
    output = shell_output("RIPSAW_HOME=#{home} #{bin}/ripsaw version")
    assert_match "Pool   not running", output
    assert_match "Release v#{version}", output
  end
end
