# Homebrew formula

`ripsaw.rb` here is a template. For each `vX.Y.Z` tag the release workflow runs
`scripts/homebrew-formula.sh`, which fills in the version and the SHA-256 of the
four release archives, checks the result with `ruby -c`, and attaches it to the
GitHub release as `ripsaw.rb`. The formula installs the prebuilt CLI, the docs,
the license and the systemd unit. It does not install the Mac dashboard.

To try a release's formula without a tap:

```sh
curl -fsSLO https://github.com/shreeve/ripsaw/releases/latest/download/ripsaw.rb
brew install --formula ./ripsaw.rb
```

## Publishing to a tap (not set up yet)

`brew install shreeve/tap/ripsaw` needs a public repository named
`shreeve/homebrew-tap` holding `Formula/ripsaw.rb`. Creating it needs the
owner's approval. Once it exists, each release needs the new `ripsaw.rb` copied
into it, by hand or by a step at the end of the `publish` job that:

1. checks out `shreeve/homebrew-tap` with a token that can push to it: a
   fine-grained personal access token or deploy key, limited to that repository
   and stored as a secret such as `HOMEBREW_TAP_TOKEN` (the workflow's own
   `GITHUB_TOKEN` cannot write to another repository);
2. copies `dist/ripsaw.rb` to `Formula/ripsaw.rb`;
3. commits "ripsaw X.Y.Z" and pushes.

Run `brew audit --strict --online shreeve/tap/ripsaw` and
`brew test shreeve/tap/ripsaw` after the first publish.

Homebrew installs keep their own copy of the executable, so update them with
`brew upgrade ripsaw` rather than `ripsaw update`.
