# Homebrew formula

`ripsaw.rb` here is a template. For each `vX.Y.Z` tag the release workflow runs
`scripts/homebrew-formula.sh`, which fills in the version and the SHA-256 of the
four release archives, checks the result with `ruby -c`, and attaches it to the
GitHub release as `ripsaw.rb`. The formula installs the prebuilt CLI, the docs,
the license and the systemd unit. `ripsaw-app.rb` is the same kind of template
for the Mac app's cask, filled in with the version and the SHA-256 of
`Ripsaw-vX.Y.Z.zip`. The cask installs the formula too.

```sh
brew install shreeve/tap/ripsaw                          # the CLI, macOS or Linux
brew install shreeve/tap/ripsaw shreeve/tap/ripsaw-app   # the CLI and the Mac app
```

The cask depends on the formula, and Homebrew trusts each item of a tap
separately. Naming only the cask fails with "Refusing to load formula" unless the
formula or the whole tap is already trusted (`brew trust shreeve/tap`).

## Publishing a release to the tap

The tap is `shreeve/homebrew-tap`. After the release workflow finishes, copy the
release's two files in by hand from a checkout of the tap:

```sh
gh release download vX.Y.Z -R shreeve/ripsaw -p ripsaw.rb -O Formula/ripsaw.rb --clobber
gh release download vX.Y.Z -R shreeve/ripsaw -p ripsaw-app.rb -O Casks/ripsaw-app.rb --clobber
git add Formula/ripsaw.rb Casks/ripsaw-app.rb && git commit -m "Update Ripsaw to X.Y.Z" && git push
```

Then run `brew update`, `brew audit --strict --online shreeve/tap/ripsaw` and
`brew test shreeve/tap/ripsaw`. A final step in the `publish` job could do the
copy. It would need a token that can push to the tap, since the workflow's own
`GITHUB_TOKEN` cannot write to another repository.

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
Release workflow by hand on `main`: it builds, signs and tests, and publishes
nothing.

## Updating

Homebrew installs keep their own copy of the executable, so update them with
`brew upgrade ripsaw` rather than `ripsaw update`.
A pool that is already running keeps its release until it exits, normally after
an idle minute; the next run starts the new one.

The app updates itself with Sparkle, or with `brew upgrade ripsaw-app`. After it
updates itself, run `brew upgrade ripsaw` to bring the CLI to the same release.
