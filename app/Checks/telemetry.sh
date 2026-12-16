#!/bin/bash
set -eu
cd "$(dirname "$0")/.."
build=$(mktemp -d)
trap 'rm "$build"/*; rmdir "$build"' EXIT
sed '/^@main$/d' Mac/RipsawApp.swift > "$build/App.swift"
clang -c Mac/HostIO.c -o "$build/HostIO.o"
swiftc -parse-as-library -import-objc-header Mac/HostIO.h -framework IOKit \
    "$build/HostIO.o" "$build/App.swift" Core/*.swift \
    Mac/{Charts,Dialogs,Jobs,Monitor,Overview,PlotRenderer,TargetPicker}.swift \
    Checks/TelemetryCheck.swift -o "$build/check"
"$build/check" "$@"
