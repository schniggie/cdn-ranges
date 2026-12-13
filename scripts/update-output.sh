#!/usr/bin/env bash
# Regenerates the published range lists in output/.
#
# Layout (kept backwards compatible with the original Node.js based lists):
#   output/all-cdn.txt          IPv4 ranges of all providers
#   output/all-cdn-ipv6.txt     IPv6 ranges of all providers
#   output/all-cdn.csv          provider,type,range for all providers
#   output/<provider>.txt       IPv4 ranges of a single provider
#   output/<provider>-ipv6.txt  IPv6 ranges of a single provider
#   output/.lastrun             timestamp of the last successful run
#
# A provider that fails to fetch does not abort the run. cdn-ranges exits 2
# and writes that provider's name to the failures file; this script then
# copies the provider's rows from the previous output/all-cdn.csv. The run
# still fails when every provider fails (exit 1) or the regression checks
# below reject the snapshot. On GitHub Actions the failures are also
# workflow warnings.
#
# Usage: scripts/update-output.sh [path-to-cdn-ranges-binary]
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
bin="${1:-}"
out="${repo_root}/output"

if [[ -z "${bin}" ]]; then
  bin="$(mktemp -d)/cdn-ranges"
  (cd "${repo_root}" && go build -o "${bin}" ./cmd/cdn-ranges)
fi

mkdir -p "${out}"

# Fetch everything exactly once into a temporary file; all other files are
# derived from this snapshot so they are guaranteed to be consistent with
# each other. The published files are only replaced once the snapshot has
# passed the regression checks below.
new_csv="$(mktemp)"
fail_file="$(mktemp)"
trap 'rm -f "${new_csv}" "${fail_file}"' EXIT

status=0
"${bin}" -format csv -output "${new_csv}" -failures "${fail_file}" || status=$?
if [[ "${status}" -ne 0 && "${status}" -ne 2 ]]; then
  echo "ERROR: cdn-ranges exited ${status}" >&2
  exit "${status}"
fi

keep_previous_provider() { # <provider name>
  local provider="$1"
  local filtered kept
  if [[ ! "${provider}" =~ ^[A-Za-z0-9._+-]+$ ]]; then
    echo "[Warn] Ignoring unexpected provider name in failures file" >&2
    return
  fi

  filtered="$(mktemp)"
  awk -F, -v p="${provider}" 'NR == 1 || tolower($1) != tolower(p)' "${new_csv}" > "${filtered}"
  mv "${filtered}" "${new_csv}"

  if [[ -s "${out}/all-cdn.csv" ]]; then
    kept="$(awk -F, -v p="${provider}" 'NR > 1 && tolower($1) == tolower(p) { n++ } END { print n + 0 }' "${out}/all-cdn.csv")"
    awk -F, -v p="${provider}" 'NR > 1 && tolower($1) == tolower(p)' "${out}/all-cdn.csv" >> "${new_csv}"
    echo "[Warn] ${provider}: fetch failed; kept ${kept} previous ranges" >&2
    if [[ -n "${GITHUB_ACTIONS:-}" ]]; then
      echo "::warning title=${provider}::Fetch failed; kept ${kept} previous ranges"
    fi
  else
    echo "[Warn] ${provider}: fetch failed and there is no previous output to keep" >&2
    if [[ -n "${GITHUB_ACTIONS:-}" ]]; then
      echo "::warning title=${provider}::Fetch failed and there is no previous output to keep"
    fi
  fi
}

if [[ -s "${fail_file}" ]]; then
  while IFS= read -r provider; do
    [[ -z "${provider}" ]] && continue
    keep_previous_provider "${provider}"
  done < "${fail_file}"
elif [[ "${status}" -eq 2 ]]; then
  echo "[Warn] cdn-ranges reported a partial failure but did not name a provider" >&2
fi

count_provider() { # <csv> <provider, any case>
  awk -F, -v p="$2" 'NR > 1 && tolower($1) == tolower(p) { n++ } END { print n + 0 }' "$1"
}
count_all() {
  awk 'NR > 1 { n++ } END { print n + 0 }' "$1"
}

# Regression guard: a provider that used to have ranges but now has none,
# or a total that shrank by more than 30 %, points at a broken source rather
# than a real change. Abort instead of publishing a degraded list.
if [[ -s "${out}/all-cdn.csv" ]]; then
  old_total="$(count_all "${out}/all-cdn.csv")"
  new_total="$(count_all "${new_csv}")"
  if (( new_total * 10 < old_total * 7 )); then
    echo "ERROR: total ranges dropped from ${old_total} to ${new_total}" >&2
    exit 1
  fi

  while read -r provider; do
    old_n="$(count_provider "${out}/all-cdn.csv" "${provider}")"
    new_n="$(count_provider "${new_csv}" "${provider}")"
    if (( old_n > 0 && new_n == 0 )); then
      echo "ERROR: ${provider} previously had ${old_n} ranges, now none" >&2
      exit 1
    fi
  done < <("${bin}" -list)
fi

mv "${new_csv}" "${out}/all-cdn.csv"
rm -f "${fail_file}"
trap - EXIT

awk -F, 'NR > 1 && $2 == "ipv4" { print $3 }' "${out}/all-cdn.csv" > "${out}/all-cdn.txt"
awk -F, 'NR > 1 && $2 == "ipv6" { print $3 }' "${out}/all-cdn.csv" > "${out}/all-cdn-ipv6.txt"

while read -r provider; do
  file="${out}/${provider,,}"
  awk -F, -v p="${provider}" 'NR > 1 && tolower($1) == tolower(p) && $2 == "ipv4" { print $3 }' \
    "${out}/all-cdn.csv" > "${file}.txt"
  awk -F, -v p="${provider}" 'NR > 1 && tolower($1) == tolower(p) && $2 == "ipv6" { print $3 }' \
    "${out}/all-cdn.csv" > "${file}-ipv6.txt"
done < <("${bin}" -list)

date -u +"%Y-%m-%dT%H:%M:%SZ" > "${out}/.lastrun"

echo "[Info] Range counts:"
while read -r provider; do
  printf '[Info] %s: %s\n' "${provider}" "$(count_provider "${out}/all-cdn.csv" "${provider}")"
done < <("${bin}" -list)
