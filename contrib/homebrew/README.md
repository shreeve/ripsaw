# Homebrew formula

`ripsaw.rb` here is a template. For each `vX.Y.Z` tag the release workflow runs
`scripts/homebrew-formula.sh`, which fills in the version and the SHA-256 of the
four release archives, checks the result with `ruby -c`, and attaches it to the
GitHub release as `ripsaw.rb`. The formula installs the prebuilt CLI, the docs,
the license and the systemd unit. It does not install the Mac dashboard.

```sh
brew install shreeve/tap/ripsaw
```

## Publishing a release to the tap

The tap is `shreeve/homebrew-tap`. After the release workflow finishes, copy the
release's `ripsaw.rb` in by hand from a checkout of the tap:

```sh
gh release download vX.Y.Z -R shreeve/ripsaw -p ripsaw.rb -O Formula/ripsaw.rb --clobber
git add Formula/ripsaw.rb && git commit -m "Update Ripsaw to X.Y.Z" && git push
```

Then run `brew update`, `brew audit --strict --online shreeve/tap/ripsaw` and
`brew test shreeve/tap/ripsaw`. A final step in the `publish` job could do the
copy. It would need a token that can push to the tap, since the workflow's own
`GITHUB_TOKEN` cannot write to another repository.

## The Mac app

There is no cask yet. Homebrew marks cask downloads as quarantined, and
Gatekeeper rejects an app that is only signed ad hoc, as `Ripsaw.app` is. A cask
needs releases signed with a Developer ID and notarized.

## Updating

Homebrew installs keep their own copy of the executable, so update them with
`brew upgrade ripsaw` rather than `ripsaw update`.
A pool that is already running keeps its release until it exits, normally after
an idle minute; the next run starts the new one.
