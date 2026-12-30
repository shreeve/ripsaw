# Homebrew

Homebrew has two names, for two kinds of machine:

```sh
brew install --cask shreeve/tap/ripsaw-app   # a Mac: the app, with the ripsaw command inside it
brew install shreeve/tap/ripsaw              # Linux, or the command alone on a Mac
```

Use one of them. If the formula is already installed when the cask is, Homebrew
keeps the formula's `ripsaw` on the path and says so. To change over, run
`brew uninstall ripsaw` and then `brew reinstall --cask ripsaw-app`.

`ripsaw.rb` and `ripsaw-app.rb` here are templates. For each `vX.Y.Z` tag the
release workflow runs `scripts/homebrew-formula.sh`, which fills in the version
and the SHA-256 of the four archives and of `Ripsaw.dmg`, checks the results
with `ruby -c`, and attaches them to the draft release.

## Publishing a release to the tap

The tap is `shreeve/homebrew-tap`, and its `release/release ripsaw X.Y.Z` cuts
the release: it copies the two files into the tap after publishing. If only that
failed, run `release/release ripsaw X.Y.Z --cask`. Then run `brew update` and
`brew audit --strict --online shreeve/tap/ripsaw`.

## The Mac app

Homebrew marks cask downloads as quarantined, and Gatekeeper then refuses an app
that is not notarized. So a tag build must sign the app with the Developer ID
and have Apple notarize it (`scripts/sign-app.sh`), from four repository secrets:

| Secret | Holds |
|---|---|
| `DEVELOPER_ID_P12` | the certificate and its private key, a `.p12` in base64 |
| `DEVELOPER_ID_P12_PASSWORD` | the password of that `.p12` |
| `NOTARY_APPLE_ID` | the Apple Account email |
| `NOTARY_PASSWORD` | an app-specific password for it |

The certificate expires on 2028-01-29. To try signing without a release, run the
Release workflow by hand on `main`: it builds, signs and tests, and makes no
release.

## Updating

The app updates itself and its command with Sparkle, as does `ripsaw update`.
Homebrew leaves apps that update themselves alone, unless you name the cask:
`brew upgrade --cask ripsaw-app`.

The formula keeps its own copy of the executable, so update that with
`brew upgrade ripsaw` rather than `ripsaw update`. A pool that is already
running keeps its release until it exits, normally after an idle minute; the
next run starts the new one.
