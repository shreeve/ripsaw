# Template: the release workflow renders this file with scripts/homebrew-formula.sh
# and attaches the result to each GitHub release as ripsaw-app.rb. Do not fill it in by hand.
cask "ripsaw-app" do
  version "@VERSION@"
  sha256 "@SHA256_APP@"

  url "https://github.com/shreeve/ripsaw/releases/download/v#{version}/Ripsaw-v#{version}.zip"
  name "Ripsaw"
  desc "Dashboard for Ripsaw's shared CPU budget, local and over SSH"
  homepage "https://github.com/shreeve/ripsaw"

  livecheck do
    url "https://github.com/shreeve/ripsaw/releases/latest/download/appcast.xml"
    strategy :sparkle
  end

  auto_updates true
  depends_on formula: "shreeve/tap/ripsaw"
  depends_on macos: :sonoma

  app "Ripsaw.app"

  zap trash: [
    "~/Library/Caches/com.shreeve.ripsaw",
    "~/Library/HTTPStorages/com.shreeve.ripsaw",
    "~/Library/Preferences/com.shreeve.ripsaw.plist",
  ]
end
