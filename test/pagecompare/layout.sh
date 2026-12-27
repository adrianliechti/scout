#!/bin/sh
# Compare two builds with the same responses and saved DOMs. See README.md.
set -eu
umask 077
case "${1:-}:$#" in
    record:2|run:3|run:4) ;;
    *) echo "Usage: $0 record CORPUS | run CORPUS OUT [BASELINE]" >&2; exit 2 ;;
esac
here=$(CDPATH= cd -P "$(dirname "$0")" && pwd)
root=$(CDPATH= cd "$here/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -f "$tmp/pagecompare" "$tmp/pageperf"; rmdir "$tmp"' EXIT
if [ -z "${PAGECOMPARE:-}" ]; then
    PAGECOMPARE=$tmp/pagecompare
    (cd "$root" && go build -o "$PAGECOMPARE" ./test/pagecompare)
fi
if [ -z "${PAGEPERF:-}" ]; then
    PAGEPERF=$tmp/pageperf
    (cd "$root" && go build -o "$PAGEPERF" ./test/pageperf)
fi

corpus=$2
list=${PAGES:-$here/layout.txt}
if [ "$1" = record ]; then
    mkdir -p "$corpus"
    if [ -f "$corpus/pages.txt" ]; then
        cmp "$list" "$corpus/pages.txt"
    else
        cp "$list" "$corpus/pages.txt"
    fi
else
    out=$3
    base=${4:-}
    test -r "$corpus/pages.txt" || { echo "Missing $corpus/pages.txt" >&2; exit 1; }
    if [ -n "$base" ]; then
        cmp "$corpus/pages.txt" "$base/pages.txt"
    fi
    mkdir -p "$(dirname "$out")"
    mkdir "$out" # each run gets its own images and JSON Lines files
    cp "$corpus/pages.txt" "$out/pages.txt"
fi
list=$corpus/pages.txt
home=https://www.blick.ch/
article=$(awk -v home="$home" 'index($1, home) == 1 && $1 != home {print $1; exit}' "$list")
watch='header,main,h1,h2,article p,h1 ~ *'
failed=0
# Keep the other pages and reports if one navigation fails.
check() {
    "$@" || failed=1
}
delayed() {
    command=$1
    shift
    check "$command" -delay 25ms -font-delay 40ms -style-delay 30ms -image-delay 125ms "$@"
}
for size in 1280x850 390x844; do
    data=$corpus/$size
    w=${size%x*}
    h=${size#*x}
    if [ "$1" = record ]; then
        mkdir -p "$data/rec" "$data/snapshots"
        echo "Recording $size"
        if [ -n "$article" ]; then
            check "$PAGEPERF" -systemfonts -record -reload -via "$home" -w "$w" -h "$h" -n 1 -scroll 3 \
                -settle 1250ms -dir "$data/rec" "$article"
        fi
        check "$PAGEPERF" -systemfonts -record -reload -w "$w" -h "$h" -n 1 -scroll 3 \
            -settle 1250ms -dir "$data/rec" -list "$list"
        check "$PAGECOMPARE" -systemfonts -record -replay "$data/rec" -viewport "$size" \
            -q -snapshot -freeze -css-audit -wait 1250ms -list "$list" -o "$data/snapshots" \
            -json "$data/audit.jsonl"
        continue
    fi

    echo "Static comparison at $size"
    dest=$out/$size
    check "$PAGECOMPARE" -systemfonts -q -freeze -wait 600ms -viewport "$size" \
        -list "$list" -j "${JOBS:-2}" -from "$data/snapshots" -replay "$data/rec" \
        -o "$dest/static" -json "$out/static.jsonl"
    echo "Scripted comparison at $size"
    delayed "$PAGECOMPARE" -systemfonts -q -freeze -wait 600ms -viewport "$size" \
        -list "$list" -shifts -replay "$data/rec" -o "$dest/load" -json "$out/load.jsonl"
    echo "Scroll and reload at $size"
    delayed "$PAGEPERF" -systemfonts -w "$w" -h "$h" -n 1 -dir "$data/rec" \
        -settle 600ms -scroll 3 -reload -list "$list" -json "$dest/scroll.jsonl"
    if [ -n "$article" ]; then
        echo "Blick navigation at $size"
        delayed "$PAGEPERF" -systemfonts -w "$w" -h "$h" -n 1 -dir "$data/rec" \
            -settle 600ms -scroll 3 -reload -via "$home" -watch "$watch" \
            -frames "$dest/frames" -json "$dest/navigation.jsonl" "$article"
        echo "Blick with slow fonts at $size"
        check "$PAGECOMPARE" -systemfonts -q -freeze -wait 900ms -viewport "$size" \
            -delay 25ms -font-delay 180ms -style-delay 125ms -image-delay 350ms \
            -shifts -watch "$watch" -replay "$data/rec" -o "$dest/slow" -json "$out/slow.jsonl" "$article"
        echo "Blick first frames with late fonts at $size"
        check "$PAGEPERF" -systemfonts -w "$w" -h "$h" -n 1 -dir "$data/rec" \
            -delay 25ms -font-delay 900ms -style-delay 125ms -image-delay 350ms \
            -settle 1200ms -scroll 0 -watch "$watch" -frames "$dest/late-font" -frame-interval 100ms \
            -json "$dest/late-font.jsonl" "$article"
    fi
done
if [ "$1" = record ]; then
    cat "$corpus"/*x*/audit.jsonl >"$corpus/audit.jsonl"
    "$PAGECOMPARE" -report "$corpus/audit.jsonl" >"$corpus/audit.md"
else
    for mode in static load slow; do
        if [ "$mode" = slow ] && [ -z "$article" ]; then continue; fi
        set -- -report "$out/$mode.jsonl" -top 60
        if [ -n "$base" ] && { [ "$mode" != slow ] || [ -f "$base/$mode.jsonl" ]; }; then
            set -- "$@" -base "$base/$mode.jsonl"
        fi
        "$PAGECOMPARE" "$@" >"$out/$mode.md"
    done
    set -- -dashboard "$out"
    if [ -n "$base" ]; then set -- "$@" -base "$base"; fi
    "$PAGECOMPARE" "$@" >"$out/index.html"
    echo "Report in $out/index.html"
fi
exit "$failed"
