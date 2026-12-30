# Template: the release workflow renders this file with scripts/homebrew-formula.sh
# and attaches the result to each GitHub release as ripsaw-app.rb. Do not fill it in by hand.
cask "ripsaw-app" do
  version "@VERSION@"
  sha256 "@SHA256_APP@"

  url "https://github.com/shreeve/ripsaw/releases/download/v#{version}/Ripsaw.dmg"
  name "Ripsaw"
  desc "Shared CPU budget for builds, tests and AI coding agents"
  homepage "https://github.com/shreeve/ripsaw"

  livecheck do
    url "https://github.com/shreeve/ripsaw/releases/latest/download/appcast.xml"
    strategy :sparkle
  end

  auto_updates true
  depends_on macos: :sonoma

  app "Ripsaw.app"
  binary "#{appdir}/Ripsaw.app/Contents/Helpers/ripsaw"

  zap trash: [
    "~/Library/Caches/com.shreeve.ripsaw",
    "~/Library/HTTPStorages/com.shreeve.ripsaw",
    "~/Library/Preferences/com.shreeve.ripsaw.plist",
  ]
end
