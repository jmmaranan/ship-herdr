#!/bin/sh
# Installer for ship-herdr (https://github.com/jmmaranan/ship-herdr)
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/jmmaranan/ship-herdr/main/install.sh | sh
#   curl -fsSL https://raw.githubusercontent.com/jmmaranan/ship-herdr/main/install.sh | sh -s -- --version v0.1.0
#
# Environment variables:
#   SHIP_VERSION         Release tag to install (default: latest)
#   SHIP_INSTALL_DIR     Destination directory (default: ~/.local/bin, or /usr/local/bin as root)
#   SHIP_NO_COMPLETIONS  Set to 1 to skip installing shell completions
#   SHIP_REPO            Override GitHub repo (default: jmmaranan/ship-herdr)

set -eu

REPO="${SHIP_REPO:-jmmaranan/ship-herdr}"
PROJECT="ship-herdr"
BINARY="ship"
VERSION="${SHIP_VERSION:-}"
INSTALL_DIR="${SHIP_INSTALL_DIR:-}"
NO_COMPLETIONS="${SHIP_NO_COMPLETIONS:-0}"
DRY_RUN=0

usage() {
	cat <<EOF
Install ${BINARY} (${PROJECT}) from GitHub Releases.

Usage:
  install.sh [options]

Options:
  -v, --version <tag>   Install a specific release tag (e.g. v0.1.0)
  -d, --dir <path>      Install binary into <path> (default: ~/.local/bin)
  --no-completions      Skip installing shell completions
  --dry-run             Show detected platform, URL, and target without installing
  -h, --help            Show this help message
EOF
}

say() {
	printf '%s\n' "$*"
}

err() {
	printf 'error: %s\n' "$*" >&2
	exit 1
}

need_cmd() {
	command -v "$1" >/dev/null 2>&1 || err "required command not found: $1"
}

while [ "$#" -gt 0 ]; do
	case "$1" in
	-v | --version)
		[ "$#" -ge 2 ] || err "missing value for $1"
		VERSION="$2"
		shift 2
		;;
	-d | --dir)
		[ "$#" -ge 2 ] || err "missing value for $1"
		INSTALL_DIR="$2"
		shift 2
		;;
	--no-completions)
		NO_COMPLETIONS=1
		shift
		;;
	--dry-run)
		DRY_RUN=1
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		err "unknown option: $1 (try --help)"
		;;
	esac
done

detect_os() {
	case "$(uname -s)" in
	Linux) printf 'linux' ;;
	Darwin) printf 'darwin' ;;
	*) err "unsupported OS: $(uname -s) (supported: linux, darwin)" ;;
	esac
}

detect_arch() {
	case "$(uname -m)" in
	x86_64 | amd64) printf 'amd64' ;;
	aarch64 | arm64) printf 'arm64' ;;
	*) err "unsupported architecture: $(uname -m) (supported: amd64, arm64)" ;;
	esac
}

download() {
	url="$1"
	dest="$2"
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL --retry 3 --connect-timeout 15 -o "$dest" "$url"
	elif command -v wget >/dev/null 2>&1; then
		wget -qO "$dest" "$url"
	else
		err "either curl or wget is required to download ${PROJECT}"
	fi
}

resolve_latest_tag() {
	# Prefer redirect inspection on /releases/latest to avoid GitHub API rate limits.
	if command -v curl >/dev/null 2>&1; then
		eff="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/${REPO}/releases/latest" 2>/dev/null || true)"
		case "$eff" in
		*/releases/tag/*)
			printf '%s' "${eff##*/releases/tag/}"
			return 0
			;;
		esac
	fi

	# Fallback to GitHub Releases API.
	api_url="https://api.github.com/repos/${REPO}/releases/latest"
	if command -v curl >/dev/null 2>&1; then
		body="$(curl -fsSL "$api_url" 2>/dev/null || true)"
	elif command -v wget >/dev/null 2>&1; then
		body="$(wget -qO- "$api_url" 2>/dev/null || true)"
	else
		body=""
	fi
	tag="$(printf '%s\n' "$body" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
	[ -n "$tag" ] || err "could not determine latest release tag from https://github.com/${REPO}/releases (pass --version vX.Y.Z)"
	printf '%s' "$tag"
}

sha256_file() {
	file="$1"
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$file" | awk '{ print $1 }'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$file" | awk '{ print $1 }'
	elif command -v openssl >/dev/null 2>&1; then
		openssl dgst -sha256 "$file" | awk '{ print $NF }'
	else
		err "no SHA-256 tool found (need sha256sum, shasum, or openssl)"
	fi
}

OS="$(detect_os)"
ARCH="$(detect_arch)"

if [ -z "$INSTALL_DIR" ]; then
	if [ "$(id -u)" -eq 0 ]; then
		INSTALL_DIR="/usr/local/bin"
	else
		INSTALL_DIR="${XDG_BIN_HOME:-$HOME/.local/bin}"
	fi
fi

if [ -z "$VERSION" ]; then
	if [ "$DRY_RUN" -eq 1 ]; then
		TAG="latest"
		VER="<latest>"
	else
		TAG="$(resolve_latest_tag)"
		VER="${TAG#v}"
	fi
else
	case "$VERSION" in
	v*)
		TAG="$VERSION"
		VER="${VERSION#v}"
		;;
	*)
		TAG="v${VERSION}"
		VER="$VERSION"
		;;
	esac
fi

ARCHIVE="${PROJECT}_${VER}_${OS}_${ARCH}.tar.gz"
BASE_URL="https://github.com/${REPO}/releases/download/${TAG}"
ARCHIVE_URL="${BASE_URL}/${ARCHIVE}"
CHECKSUMS_URL="${BASE_URL}/checksums.txt"

if [ "$DRY_RUN" -eq 1 ]; then
	say "repo:        ${REPO}"
	say "platform:    ${OS}/${ARCH}"
	say "tag:         ${TAG}"
	say "archive:     ${ARCHIVE_URL}"
	say "checksums:   ${CHECKSUMS_URL}"
	say "install_dir: ${INSTALL_DIR}"
	exit 0
fi

need_cmd tar

TMPDIR_WORK="$(mktemp -d 2>/dev/null || mktemp -d -t ship-herdr)"
trap 'rm -rf "$TMPDIR_WORK"' EXIT INT TERM

say "Installing ${BINARY} ${TAG} (${OS}/${ARCH}) from https://github.com/${REPO}..."
download "$ARCHIVE_URL" "${TMPDIR_WORK}/${ARCHIVE}"
download "$CHECKSUMS_URL" "${TMPDIR_WORK}/checksums.txt"

EXPECTED_SHA="$(awk -v f="$ARCHIVE" '$2 == f { print $1; exit }' "${TMPDIR_WORK}/checksums.txt")"
[ -n "$EXPECTED_SHA" ] || err "checksum entry for ${ARCHIVE} not found in checksums.txt"
ACTUAL_SHA="$(sha256_file "${TMPDIR_WORK}/${ARCHIVE}")"
if [ "$EXPECTED_SHA" != "$ACTUAL_SHA" ]; then
	err "SHA-256 mismatch for ${ARCHIVE}: expected ${EXPECTED_SHA}, got ${ACTUAL_SHA}"
fi
say "Verified SHA-256 checksum."

tar -xzf "${TMPDIR_WORK}/${ARCHIVE}" -C "$TMPDIR_WORK"
[ -f "${TMPDIR_WORK}/${BINARY}" ] || err "extracted archive did not contain ${BINARY}"

mkdir -p "$INSTALL_DIR"
cp "${TMPDIR_WORK}/${BINARY}" "${TMPDIR_WORK}/${BINARY}.install"
chmod 0755 "${TMPDIR_WORK}/${BINARY}.install"
mv -f "${TMPDIR_WORK}/${BINARY}.install" "${INSTALL_DIR}/${BINARY}"

say "Installed ${INSTALL_DIR}/${BINARY}"

if [ "$NO_COMPLETIONS" -ne 1 ] && [ -d "${TMPDIR_WORK}/completions" ]; then
	if [ "$(id -u)" -eq 0 ]; then
		[ -d /usr/share/bash-completion/completions ] && [ -f "${TMPDIR_WORK}/completions/ship.bash" ] &&
			cp "${TMPDIR_WORK}/completions/ship.bash" /usr/share/bash-completion/completions/ship
		[ -d /usr/share/zsh/site-functions ] && [ -f "${TMPDIR_WORK}/completions/_ship" ] &&
			cp "${TMPDIR_WORK}/completions/_ship" /usr/share/zsh/site-functions/_ship
		[ -d /usr/share/fish/vendor_completions.d ] && [ -f "${TMPDIR_WORK}/completions/ship.fish" ] &&
			cp "${TMPDIR_WORK}/completions/ship.fish" /usr/share/fish/vendor_completions.d/ship.fish
	else
		bash_comp_dir="${XDG_DATA_HOME:-$HOME/.local/share}/bash-completion/completions"
		if [ -f "${TMPDIR_WORK}/completions/ship.bash" ]; then
			mkdir -p "$bash_comp_dir"
			cp "${TMPDIR_WORK}/completions/ship.bash" "${bash_comp_dir}/ship"
		fi
		if [ -f "${TMPDIR_WORK}/completions/ship.fish" ] && { command -v fish >/dev/null 2>&1 || [ -d "${XDG_CONFIG_HOME:-$HOME/.config}/fish" ]; }; then
			fish_comp_dir="${XDG_CONFIG_HOME:-$HOME/.config}/fish/completions"
			mkdir -p "$fish_comp_dir"
			cp "${TMPDIR_WORK}/completions/ship.fish" "${fish_comp_dir}/ship.fish"
		fi
		if [ -f "${TMPDIR_WORK}/completions/_ship" ] && [ -d "${HOME}/.zfunc" ]; then
			cp "${TMPDIR_WORK}/completions/_ship" "${HOME}/.zfunc/_ship"
		fi
	fi
fi

if "${INSTALL_DIR}/${BINARY}" --version >/dev/null 2>&1; then
	say "Version: $("${INSTALL_DIR}/${BINARY}" --version)"
fi

case ":${PATH:-}:" in
*":${INSTALL_DIR}:"*) ;;
*)
	say ""
	say "Note: ${INSTALL_DIR} is not on your PATH. Add it to your shell profile:"
	say "  export PATH=\"${INSTALL_DIR}:\$PATH\""
	;;
esac

if ! command -v hc >/dev/null 2>&1; then
	say ""
	say "Note: herdr-core (hc) was not found on PATH."
	say "ship-herdr requires hc to manage persistent terminal sessions:"
	say "  https://github.com/herdrdev/herdr-core"
fi
