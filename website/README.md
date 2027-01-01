# Ripsaw website

[shreeve.github.io/ripsaw](https://shreeve.github.io/ripsaw/) runs a single Rip page with Tailwind and custom CSS. The processor illustration and chart share a dark palette. All assets are served locally.

## Build and preview

From the Ripsaw repository root, with Bash, Python 3 and a [Rip checkout](https://github.com/shreeve/rip) at `~/Data/Code/rip` or the path given by `RIP`, run

```sh
website/build.sh
python3 -m http.server 8417 --bind 127.0.0.1 --directory website/dist
```

Open http://127.0.0.1:8417/ and test a phone width as well as a desktop width. Check the demo, screenshot switcher, zoom, copy buttons and direct links to `#demo`, `#dashboard` and `#install`. The same build runs under the Pages project path `/ripsaw/`.

## Edit

- `app/routes/index.rip` contains the main page, agent guidance and installation commands.
- `app/components/pool.rip` steps through the [worked example](../DESIGN.md#one-changing-run). The graph illustrates events on a 10-CPU host with a budget of eight and no other holds. The spacing does not represent elapsed time. [TestFanOut](../cmd/ripsaw/cli_test.go) exercises the underlying behavior.
- `app/components/tour.rip` presents native SwiftUI captures using sample data. They come from scenes 40 to 42 of the Debug app: Stacked, Job details and Themes show This Mac, Heatmap shows the Linux builder, Solo shows an exclusive run and Overview shows three hosts. The v0.5.16 Retina captures use Medium, Apple light or Vibrant dark. The [native review guide](../app/README.md#native-design-review) has the commands. Keep real machine names and job data out of captures, and keep the transparency when converting to WebP, or the window's rounded corners turn black.
- `app/components/ui.rip` contains icons and copyable snippets. `app/index.html` boots Rip, loads the Tailwind runtime and provides a fallback. `app/index.css` controls the custom styling.
- `app/assets/` contains optimized WebP images, the generated processor artwork based on Ripsaw’s app mark, Inter and license notices. The build copies the icon from the native asset catalog and the two browser runtimes from Rip’s `dist/@rip`.

## Publish

Commit the source and rebuilt `website/dist` together. The [Website workflow](../.github/workflows/website.yml) publishes only that directory when it changes on `main`. It also supports manual dispatch. GitHub Pages uses GitHub Actions as its source. The build includes `.nojekyll` and a deterministic `bundle.json` containing the sorted Rip modules and their content hash. Keep the release links dynamic so ordinary releases need no site rebuild.
