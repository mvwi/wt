#!/usr/bin/env bash
# Time `wt list` against throwaway repos with N worktrees.
#
#   scripts/bench-worktrees.sh [-b path/to/wt]... [sizes...]
#
# Defaults to building the current tree and sizes 5 50 200. Pass -b more than
# once to compare binaries (e.g. one built from main). gh is kept off PATH so
# the numbers are local git work only, not network.
set -euo pipefail

bins=()
while getopts "b:" opt; do
  case "$opt" in
    b) bins+=("$(cd "$(dirname "$OPTARG")" && pwd)/$(basename "$OPTARG")") ;;
    *) exit 2 ;;
  esac
done
shift $((OPTIND - 1))
sizes=("$@")
[ ${#sizes[@]} -gt 0 ] || sizes=(5 50 200)

root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

if [ ${#bins[@]} -eq 0 ]; then
  (cd "$root" && go build -o "$tmp/wt" ./cmd/wt)
  bins=("$tmp/wt")
fi

# PATH with git but no gh.
mkdir "$tmp/bin"
for tool in git perl; do ln -s "$(command -v "$tool")" "$tmp/bin/$tool"; done

g() { git -c user.name=bench -c user.email=bench@example.com "$@"; }

make_repo() { # make_repo <dir> <worktrees>
  local dir=$1 n=$2 i
  g init -q -b main "$dir/origin.git" --bare
  g clone -q "$dir/origin.git" "$dir/repo" 2>/dev/null
  cd "$dir/repo"
  g config user.name bench
  g config user.email bench@example.com
  mkdir src
  for i in $(seq 1 300); do echo "file $i" > "src/f$i.txt"; done
  g add . && g commit -qm "initial" && g push -q origin main 2>/dev/null
  for i in $(seq 1 "$n"); do
    g worktree add -q -b "bench/feat-$i" "../repo-feat-$i" origin/main
    (
      cd "../repo-feat-$i"
      echo "change $i" >> src/f1.txt
      g commit -qam "feat $i"
      # A third of the worktrees are dirty.
      if [ $((i % 3)) -eq 0 ]; then echo wip > "wip-$i.txt"; fi
    )
  done
}

time_ms() { # best of 5, in ms
  PATH="$tmp/bin" perl -MTime::HiRes=time -e '
    my $best;
    for (1..5) {
      my $t = time;
      system("@ARGV >/dev/null 2>&1");
      my $d = (time - $t) * 1000;
      $best = $d if !defined $best || $d < $best;
    }
    printf "%.0f", $best;' -- "$@"
}

printf '%-10s %-28s %10s %10s\n' worktrees binary "list" "list json"
for n in "${sizes[@]}"; do
  dir="$tmp/n$n"
  mkdir "$dir"
  make_repo "$dir" "$n"
  cd "$dir/repo"
  for bin in "${bins[@]}"; do
    printf '%-10s %-28s %8sms %8sms\n' "$n" "$(basename "$(dirname "$bin")")/$(basename "$bin")" \
      "$(time_ms "$bin" list)" "$(time_ms "$bin" list --output json)"
  done
done
