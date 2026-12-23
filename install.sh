#!/bin/sh
# springcode installer.
#
#   curl -fsSL https://raw.githubusercontent.com/fewmysteriessolved/springcode/main/install.sh | bash
#
# Downloads the prebuilt `spring` binary for this machine from GitHub
# Releases, checks its SHA-256, and puts it in ~/.local/bin.
#
# Options (as environment variables, or arguments when run as a file):
#   SPRING_VERSION=v0.1.0       or  --version v0.1.0   install that release (default: latest)
#   SPRING_INSTALL_DIR=/path    or  --dir /path        install there (default: ~/.local/bin)
#   SPRING_DOWNLOAD_BASE=URL    download from URL instead of GitHub (mirrors, testing)
#
# With `| bash`, pass arguments like this: curl -fsSL … | bash -s -- --version v0.1.0

set -eu

REPO="fewmysteriessolved/springcode"
PROTO='=https'

# Colours only when writing to a terminal.
if [ -t 1 ]; then
	MUTED='\033[0;2m' RED='\033[0;31m' ORANGE='\033[38;5;208m' BOLD='\033[1m' NC='\033[0m'
else
	MUTED='' RED='' ORANGE='' BOLD='' NC=''
fi

# Everything runs inside main, called on the last line, so a download cut off
# halfway can't run half a script.
main() {
	version="${SPRING_VERSION:-latest}"
	dir="${SPRING_INSTALL_DIR:-$HOME/.local/bin}"
	while [ $# -gt 0 ]; do
		case "$1" in
		--version) [ $# -ge 2 ] || die "--version needs a value, e.g. --version v0.1.0"; version="$2"; shift 2 ;;
		--dir) [ $# -ge 2 ] || die "--dir needs a value"; dir="$2"; shift 2 ;;
		-h | --help) sed -n '2,15p' "$0" 2>/dev/null | sed 's/^# \{0,1\}//'; exit 0 ;;
		*) die "unknown option: $1 (try --help)" ;;
		esac
	done
	case "$version" in
	latest | v*) ;;
	*) version="v$version" ;;
	esac

	os=$(detect_os)
	arch=$(detect_arch "$os")
	asset="spring_${os}_${arch}.tar.gz"
	if [ -n "${SPRING_DOWNLOAD_BASE:-}" ]; then
		base="${SPRING_DOWNLOAD_BASE%/}"
		PROTO='=https,http,file'
	else
		if [ "$version" = latest ]; then
			version=$(latest_tag) || die "could not find the latest release at https://github.com/$REPO/releases"
		fi
		base="https://github.com/$REPO/releases/download/$version"
	fi

	if [ "$("$dir/spring" -version 2>/dev/null </dev/null)" = "spring $version" ]; then
		printf "springcode %s ${MUTED}is already installed at ${NC}%s${MUTED}. No update necessary.${NC}\n" "$version" "$dir/spring"
		path_hint "$dir"
		exit 0
	fi

	tmp=$(mktemp -d 2>/dev/null || mktemp -d -t spring)
	trap 'cleanup' EXIT
	trap 'exit 130' INT TERM

	printf "${MUTED}Installing ${NC}springcode ${MUTED}version: ${NC}%s ${MUTED}(%s/%s)${NC}\n" "$version" "$os" "$arch"
	download "$base/$asset" "$tmp/$asset" ||
		die "could not download $base/$asset
  Check that the release exists: https://github.com/$REPO/releases"
	fetch "$base/checksums.txt" "$tmp/checksums.txt" || die "could not download checksums.txt"
	verify "$tmp" "$asset"

	tar -xzf "$tmp/$asset" -C "$tmp"
	[ -f "$tmp/spring" ] || die "$asset does not contain a spring binary"
	mkdir -p "$dir"
	# Install via a temporary name and rename, so a running spring isn't
	# overwritten in place.
	cp "$tmp/spring" "$dir/.spring.new"
	chmod 755 "$dir/.spring.new"
	mv -f "$dir/.spring.new" "$dir/spring"

	installed=$("$dir/spring" -version 2>/dev/null | awk '{ print $2 }')
	printf "${MUTED}Installed ${NC}%s ${MUTED}to ${NC}%s\n" "${installed:-spring}" "$dir/spring"
	path_hint "$dir"
	banner
}

say() { printf '%s\n' "$*"; }
die() {
	printf "${RED}install.sh: %s${NC}\n" "$*" >&2
	exit 1
}

# latest_tag prints the tag of the newest release, from where GitHub's
# /releases/latest redirects to (no API call, so no rate limit).
latest_tag() {
	if command -v curl >/dev/null 2>&1; then
		url=$(curl -fsSLI --proto "$PROTO" --tlsv1.2 -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest")
	else
		url=$(wget -q -S -O /dev/null "https://github.com/$REPO/releases/latest" 2>&1 | awk '/^  Location: / { l = $2 } END { print l }')
	fi
	tag=${url##*/tag/}
	case "$tag" in
	v*) echo "$tag" ;;
	*) return 1 ;;
	esac
}

cleanup() {
	[ -n "${tmp:-}" ] && rm -rf "$tmp"
	# Show the cursor again in case we stopped mid-download.
	[ -t 2 ] && printf '\033[?25h' >&2
	return 0
}

# download URL FILE: with a terminal on stderr, draws a progress bar while it
# downloads; otherwise downloads quietly.
download() {
	if ! [ -t 2 ] || ! command -v curl >/dev/null 2>&1; then
		fetch "$1" "$2"
		return
	fi
	total=$(curl -fsSIL --proto "$PROTO" --tlsv1.2 "$1" 2>/dev/null |
		awk 'tolower($1) == "content-length:" { n = $2 } END { gsub(/\r/, "", n); print n + 0 }')
	curl -fsSL --proto "$PROTO" --tlsv1.2 -o "$2" "$1" &
	pid=$!
	printf '\033[?25l' >&2
	while kill -0 "$pid" 2>/dev/null; do
		progress "$2" "$total"
		sleep 0.1
	done
	status=0
	wait "$pid" || status=$?
	[ "$status" -eq 0 ] && progress "$2" "$total"
	printf '\033[?25h\n' >&2
	return "$status"
}

# progress FILE TOTAL: redraws the bar on the current line.
progress() {
	[ "$2" -gt 0 ] || return 0
	got=0
	[ -f "$1" ] && got=$(wc -c <"$1" | tr -d ' ')
	pct=$((${got:-0} * 100 / $2))
	[ "$pct" -gt 100 ] && pct=100
	width=50
	fill=$((pct * width / 100))
	bar=$(awk -v f="$fill" -v w="$width" 'BEGIN { for (i = 0; i < w; i++) printf (i < f ? "■" : "･") }')
	printf "\r${ORANGE}%s %3d%%${NC}" "$bar" "$pct" >&2
}

banner() {
	printf "\n"
	printf "${ORANGE}╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱${NC}\n"
	printf "${MUTED} code${NC}\n"
	printf "${ORANGE}${BOLD}█▀▀▀ █▀▀█ █▀▀█ ▀█▀ █▄ █ █▀▀▀${NC}\n"
	printf "${ORANGE}${BOLD}▀▀▀█ █▀▀▀ █▀█▀  █  █ ▀█ █ ▀█${NC}\n"
	printf "${ORANGE}${BOLD}▀▀▀▀ ▀    ▀  ▀ ▀▀▀ ▀  ▀ ▀▀▀▀${NC}\n"
	printf "${ORANGE}╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱${NC}\n"
	printf "\n"
	printf "To start, point springcode at a model ${MUTED}(skip if you use opencode)${NC}:\n"
	printf "  ${MUTED}https://github.com/%s#quick-start${NC}\n" "$REPO"
	printf "\n"
	printf "  cd <project>  ${MUTED}# open your project${NC}\n"
	printf "  spring        ${MUTED}# run springcode${NC}\n"
	printf "\n"
}

detect_os() {
	case "$(uname -s)" in
	Darwin) echo darwin ;;
	Linux) echo linux ;;
	*) die "unsupported OS: $(uname -s). springcode runs on macOS and Linux." ;;
	esac
}

detect_arch() {
	case "$(uname -m)" in
	x86_64 | amd64)
		# A shell under Rosetta on Apple silicon reports x86_64; use the native build.
		if [ "$1" = darwin ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || echo 0)" = 1 ]; then
			echo arm64
		else
			echo amd64
		fi
		;;
	arm64 | aarch64) echo arm64 ;;
	*) die "unsupported CPU: $(uname -m). Builds exist for amd64 and arm64." ;;
	esac
}

fetch() {
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL --proto "$PROTO" --tlsv1.2 -o "$2" "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -O "$2" "$1"
	else
		die "curl or wget is needed to download springcode"
	fi
}

verify() {
	want=$(awk -v f="$2" '$2 == f || $2 == "*" f { print $1 }' "$1/checksums.txt")
	[ -n "$want" ] || die "no checksum listed for $2"
	if command -v sha256sum >/dev/null 2>&1; then
		got=$(sha256sum "$1/$2" | awk '{ print $1 }')
	elif command -v shasum >/dev/null 2>&1; then
		got=$(shasum -a 256 "$1/$2" | awk '{ print $1 }')
	else
		die "sha256sum or shasum is needed to check the download"
	fi
	[ "$got" = "$want" ] || die "checksum mismatch for $2 (expected $want, got $got)"
}

path_hint() {
	case ":$PATH:" in
	*":$1:"*) return ;;
	esac
	say ""
	printf "${ORANGE}%s is not on your PATH.${NC} Add it:\n" "$1"
	case "${SHELL:-}" in
	*/fish) say "  fish_add_path $1" ;;
	*/zsh) say "  echo 'export PATH=\"$1:\$PATH\"' >> ~/.zshrc && source ~/.zshrc" ;;
	*/bash) say "  echo 'export PATH=\"$1:\$PATH\"' >> ~/.bashrc && source ~/.bashrc" ;;
	*) say "  export PATH=\"$1:\$PATH\"   (and add that line to your shell's startup file)" ;;
	esac
}

main "$@"
