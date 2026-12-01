#!/bin/sh
# Runs each binary in turn, <repeats> times over, one run at a time, so that
# drift in the machine falls on every binary alike. Extra latency.py flags
# come from $LATENCY_FLAGS, except the ones this script gives each run itself.
set -eu

if [ "$#" -lt 4 ]; then
    printf 'usage: %s <new-results-directory> <direct|tmux> <repeats> <binary>...\n' "$0" >&2
    exit 2
fi
here=$(CDPATH='' cd "$(dirname "$0")" && pwd)
new_results=$1
transport=$2
repeats=$3
shift 3
# A count of none would run nothing and report that nothing differed.
case $repeats in
    ''|*[!0-9]*) repeats=0 ;;
esac
if [ "$repeats" -lt 1 ]; then
    printf '<repeats> must be a whole number of at least 1\n' >&2
    exit 2
fi
# A binary's file name is its column in the table and the stem of its result
# files, so two binaries of one name would write over each other.
twice=$(for binary in "$@"; do basename "$binary"; done | sort | uniq -d | tr '\n' ' ')
if [ -n "$twice" ]; then
    printf 'more than one binary is named %s: give each binary a file name of its own\n' "$twice" >&2
    exit 2
fi
# These say which binary a run is of and where its result goes. One of them
# in the extra flags would put every binary under one label or in one file.
for flag in ${LATENCY_FLAGS:-}; do
    case "$flag" in
        --b*|--la*|--t*|--se*|--o*)
            printf 'LATENCY_FLAGS has %s: --binary, --label, --transport, --seed and --out are set by this script for each run\n' "$flag" >&2
            exit 2
            ;;
    esac
done
mkdir "$new_results"
results=$(CDPATH='' cd "$new_results" && pwd)
round=1
failed=0
finished=0
while [ "$round" -le "$repeats" ]; do
    for binary in "$@"; do
        name=$(basename "$binary")
        # shellcheck disable=SC2086 # LATENCY_FLAGS is a list of flags
        if python3 "$here/latency.py" ${LATENCY_FLAGS:-} \
            --binary "$binary" --label "$name" --transport "$transport" --seed "$round" \
            --out "$results/$name-$transport-$round.json" \
            > "$results/$name-$transport-$round.log" 2>&1; then
            printf 'done   %s %s %s\n' "$name" "$transport" "$round"
            finished=$((finished + 1))
        else
            printf 'FAILED %s %s %s: see %s\n' "$name" "$transport" "$round" "$results/$name-$transport-$round.log"
            failed=1
        fi
    done
    round=$((round + 1))
done
if [ "$finished" -eq 0 ]; then
    # A table of nothing reads as a comparison that found no difference.
    printf 'no run finished, so there is nothing to compare\n' >&2
    exit 1
fi
python3 "$here/summarize.py" "$results"
# The table is of the runs that finished; a run that did not is still a failure of the comparison.
exit "$failed"
