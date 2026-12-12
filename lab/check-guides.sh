#!/usr/bin/env bash
# Run the commands of the lab guides, to prove that the guides work as written.
#
#   lab/check-guides.sh             every guide, in order, starting from no lab
#   lab/check-guides.sh 04 05       only these guides, on the lab as it is
#
# From each guide it takes the code blocks fenced with ```sh, joins them into
# one script and runs it from the repository root; a command that fails stops
# the guide. Blocks fenced with ```sh no-check are for people only (a
# port-forward that never returns, a browser to open) and are left out.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
GUIDES="${ROOT}/lab/guides"
WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT

# The ```sh blocks of a guide, as one script.
extract() {
  awk '
    /^```sh[[:space:]]*$/ { run = 1; print "# --- " FILENAME ":" FNR; next }
    /^```/                { run = 0; next }
    run                   { print }
  ' "$1"
}

if [[ $# -eq 0 ]]; then
  echo "== starting from no lab"
  (cd "${ROOT}" && make lab-down >/dev/null 2>&1 || true)
  set -- $(cd "${GUIDES}" && ls [0-9][0-9]-*.md | cut -c1-2)
fi

failed=()
for n in "$@"; do
  guide="$(ls "${GUIDES}/${n}"-*.md 2>/dev/null | head -1 || true)"
  if [[ -z "${guide}" ]]; then
    echo "check-guides: there is no guide ${n} in lab/guides; the numbers are the file names' first two digits" >&2
    exit 2
  fi
  name="$(basename "${guide}")"
  script="${WORK}/${name}.sh"
  extract "${guide}" > "${script}"
  echo "== ${name}: $(grep -vc '^#' "${script}") lines of commands"
  start="$(date +%s)"
  if (cd "${ROOT}" && bash -euo pipefail "${script}") > "${WORK}/${name}.log" 2>&1; then
    echo "   passed in $(( $(date +%s) - start )) s"
  else
    echo "   FAILED. The last lines of its output:"
    tail -25 "${WORK}/${name}.log" | sed 's/^/   | /'
    failed+=("${name}")
    # Later guides build on a lab that works; do not pile errors on errors.
    break
  fi
done

if [[ ${#failed[@]} -gt 0 ]]; then
  echo "check-guides: ${failed[*]} does not work as written."
  echo "check-guides: run its commands by hand to see where, or read the whole output with:"
  echo "check-guides:   bash -x <(awk '/^\`\`\`sh[[:space:]]*\$/{r=1;next} /^\`\`\`/{r=0} r' lab/guides/${failed[0]})"
  exit 1
fi
echo "check-guides: every guide works as written."
