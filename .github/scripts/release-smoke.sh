#!/bin/sh
# Check a goreleaser dist directory the way a user meets the release: every
# promised file exists, checksums.txt verifies them, every archive has an SPDX
# SBOM and carries the binary and the license files, the .deb declares the
# runtime packages, and the host binary prints the version it was built for.
#
# Set SMOKE_SKIP_SBOM=1 for local runs without syft on PATH (CI must not).
set -eu

dist_dir="${1:-dist}"

fail() {
	echo "release-smoke: $1" >&2
	exit 1
}

[ -d "$dist_dir" ] || fail "dist directory not found: $dist_dir"
[ -f "$dist_dir/checksums.txt" ] || fail "checksums.txt not found in $dist_dir"

archives="$(find "$dist_dir" -maxdepth 1 -type f \( -name '*.tar.gz' -o -name '*.zip' \) | sort)"
packages="$(find "$dist_dir" -maxdepth 1 -type f -name '*.deb' | sort)"

# Linux, macOS and Windows on amd64 and arm64; the .deb is Linux only.
for want in linux_amd64.tar.gz linux_arm64.tar.gz darwin_amd64.tar.gz darwin_arm64.tar.gz \
	windows_amd64.zip windows_arm64.zip linux_amd64.deb linux_arm64.deb; do
	echo "$archives $packages" | tr ' ' '\n' | grep -q "_${want}\$" || fail "missing ${want}"
done
[ "$(echo "$archives" | wc -l)" -eq 6 ] || fail "expected 6 archives, found: ${archives}"
[ "$(echo "$packages" | wc -l)" -eq 2 ] || fail "expected 2 packages, found: ${packages}"

(
	cd "$dist_dir"
	sha256sum --check --strict --quiet checksums.txt
) || fail "checksums.txt does not verify"
for f in $archives $packages; do
	grep -q " $(basename "$f")\$" "$dist_dir/checksums.txt" || fail "$(basename "$f") is not listed in checksums.txt"
done
echo "release-smoke: checksums.txt verifies every archive and package"

if [ "${SMOKE_SKIP_SBOM:-0}" = "1" ]; then
	echo "release-smoke: SBOM check skipped (SMOKE_SKIP_SBOM=1)"
else
	for a in $archives; do
		sbom="${a}.sbom.json"
		[ -f "$sbom" ] || fail "missing SBOM: ${sbom}"
		python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1])); sys.exit(0 if "spdxVersion" in d else 1)' "$sbom" \
			|| fail "not an SPDX JSON document: ${sbom}"
	done
	echo "release-smoke: every archive has an SPDX SBOM"
fi

for a in $archives; do
	binary=kago
	case "$a" in
	*.zip)
		listing="$(unzip -Z1 "$a")"
		binary=kago.exe
		;;
	*) listing="$(tar -tzf "$a")" ;;
	esac
	for want in "$binary" LICENSE README.md CHANGELOG.md; do
		echo "$listing" | grep -qx "$want" || fail "${want} missing from $(basename "$a")"
	done
	echo "$listing" | grep -q '^THIRD_PARTY_LICENSES/.*LICENSE' || fail "third-party licenses missing from $(basename "$a")"
	echo "$listing" | grep -qx 'THIRD_PARTY_LICENSES/go/LICENSE' || fail "the Go standard library LICENSE missing from $(basename "$a")"
done
echo "release-smoke: every archive holds kago (kago.exe on Windows), LICENSE, README.md, CHANGELOG.md and THIRD_PARTY_LICENSES"

for p in $packages; do
	depends="$(dpkg-deb --field "$p" Depends)"
	for want in labwc xwayland wlr-randr mesa-vulkan-drivers; do
		echo "$depends" | tr ',' '\n' | sed 's/^ *//' | grep -qx "$want" || fail "$(basename "$p") does not depend on ${want} (Depends: ${depends})"
	done
	contents="$(dpkg-deb --contents "$p")"
	echo "$contents" | grep -q ' \./usr/bin/kago$' || fail "$(basename "$p") does not install /usr/bin/kago"
done
echo "release-smoke: every package installs /usr/bin/kago and depends on the compositor"

case "$(uname -m)" in
x86_64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) fail "unsupported host architecture $(uname -m)" ;;
esac
host_archive="$(echo "$archives" | grep "_linux_${arch}.tar.gz\$")"
version="$(basename "$host_archive" | sed "s/^kago_\(.*\)_linux_${arch}\.tar\.gz\$/\1/")"
workdir="$(mktemp -d)"
trap 'rm -rf "$workdir"' EXIT INT TERM
tar -xzf "$host_archive" -C "$workdir"
got="$("$workdir/kago" version)"
[ "$got" = "kago v${version}" ] || fail "kago version printed '${got}', want 'kago v${version}'"
"$workdir/kago" explain KGO3003 >/dev/null || fail "kago explain failed on the released binary"
echo "release-smoke: $(basename "$host_archive") runs and prints '${got}'"

echo "release-smoke: release artifacts look healthy"
