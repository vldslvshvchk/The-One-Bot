#!/bin/sh
set -eu

# Lightweight installer for The One Bot (Entware routers).
# Safe for both:
#   curl -fsSL https://vldslvshvchk.github.io/The-One-Bot/install.sh | sh
# and:
#   sh /tmp/install.sh [--repo owner/repo] [--version v0.1.0]
#
# Non-interactive install:
#   TG_BOT_TOKEN=... TG_CHAT_ID=... [TG_PROXY=...] curl -fsSL ... | sh

TMP_DIR="/opt/tmp/theonebot-install.$$"

cleanup() {
    rm -rf "$TMP_DIR"
}

quote_env_val() {
    case "$1" in
        *\'*)
            _esc=$(printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g; s/\$/\\$/g; s/`/\\`/g')
            printf '"%s"' "$_esc"
            ;;
        *)
            printf "'%s'" "$1"
            ;;
    esac
}

prompt_read() {
    _prompt="$1"
    _var_name="$2"
    _val=""
    printf "%s" "$_prompt" > /dev/tty
    if ! IFS= read -r _val < /dev/tty; then
        echo "" >&2
        echo "Failed to read input from terminal." >&2
        exit 1
    fi
    eval "$_var_name=\$_val"
}

detect_arch() {
    if command -v opkg >/dev/null 2>&1; then
        _opkg_arch=$(opkg print-architecture 2>/dev/null | awk '{print $2}' | grep -v '^all$' | tail -1 || true)
        case "$_opkg_arch" in
            mipsel*)  echo mipsle; return 0 ;;
            mips*)    echo mips; return 0 ;;
            aarch64*) echo arm64; return 0 ;;
            arm*)     echo armv7; return 0 ;;
            x86_64*)  echo amd64; return 0 ;;
        esac
    fi
    _m=$(uname -m)
    case "$_m" in
        aarch64) echo arm64 ;;
        armv7*)  echo armv7 ;;
        x86_64)  echo amd64 ;;
        mips64*|mips*)
            # Detect little vs big endian MIPS
            if printf 'I' | od -to2 2>/dev/null | awk 'NR==1{print $2}' | grep -q '1$'; then
                echo mipsle
            else
                echo mips
            fi
            ;;
        *) echo "Unsupported architecture: $_m" >&2; return 1 ;;
    esac
}

download() {
    _url="$1"; _out="$2"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --max-time 60 "$_url" -o "$_out"
    elif command -v wget >/dev/null 2>&1; then
        wget -q --timeout=60 "$_url" -O "$_out"
    else
        echo "curl or wget is required (opkg update && opkg install curl ca-certificates)." >&2
        return 1
    fi
}

main() {
    trap cleanup 0 INT TERM

    REPO="${TOB_REPO:-vldslvshvchk/The-One-Bot}"
    VERSION="${TOB_VERSION:-latest}"
    BASE_DIR=/opt/the-one-bot
    INIT_SCRIPT=/opt/etc/init.d/S98theonebot
    CONF="$BASE_DIR/config.env"

    while [ $# -gt 0 ]; do
        case "$1" in
            --repo)
                [ $# -ge 2 ] || { echo "--repo requires a value" >&2; exit 2; }
                REPO="$2"; shift 2 ;;
            --version)
                [ $# -ge 2 ] || { echo "--version requires a value" >&2; exit 2; }
                VERSION="$2"; shift 2 ;;
            *) echo "Unknown argument: $1" >&2; exit 2 ;;
        esac
    done

    if [ "$(id -u)" != "0" ]; then
        echo "Run as root." >&2
        exit 1
    fi
    if [ ! -x /bin/ndmc ]; then
        echo "/bin/ndmc not found. This installer targets compatible Entware routers." >&2
        exit 1
    fi

    ARCH=$(detect_arch)
    echo "Detected architecture: $ARCH"

    mkdir -p "$TMP_DIR"

    if [ "$VERSION" = "latest" ]; then
        echo "Resolving latest release from github.com/$REPO..."
        download "https://api.github.com/repos/$REPO/releases/latest" "$TMP_DIR/release.json"
        VERSION=$(sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$TMP_DIR/release.json" | head -1)
        [ -n "$VERSION" ] || { echo "Failed to determine latest release tag." >&2; exit 1; }
    fi

    ARCHIVE="the-one-bot-${VERSION}-linux-${ARCH}.tar.gz"
    BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"

    echo "Downloading $ARCHIVE..."
    download "${BASE_URL}/${ARCHIVE}" "$TMP_DIR/$ARCHIVE"

    if command -v sha256sum >/dev/null 2>&1; then
        echo "Verifying checksum..."
        download "${BASE_URL}/checksums.txt" "$TMP_DIR/checksums.txt"
        _expected=$(awk -v f="$ARCHIVE" '{n=$2; sub(/^\*/, "", n); if (n==f) print $1}' "$TMP_DIR/checksums.txt")
        _actual=$(sha256sum "$TMP_DIR/$ARCHIVE" | awk '{print $1}')
        if [ -z "$_expected" ]; then
            echo "Checksum entry for $ARCHIVE not found in checksums.txt!" >&2
            exit 1
        fi
        if [ "$_expected" != "$_actual" ]; then
            echo "Checksum mismatch! expected=$_expected actual=$_actual" >&2
            exit 1
        fi
        echo "Checksum OK."
    else
        echo "Warning: sha256sum not found, skipping checksum verification." >&2
    fi

    tar -xzf "$TMP_DIR/$ARCHIVE" -C "$TMP_DIR"

    if [ -x "$INIT_SCRIPT" ]; then
        "$INIT_SCRIPT" stop >/dev/null 2>&1 || true
    fi

    mkdir -p "$BASE_DIR/data" /opt/etc/init.d /opt/var/log
    cp -f "$TMP_DIR/the-one-bot" "$BASE_DIR/the-one-bot"
    cp -f "$TMP_DIR/uninstall.sh" "$BASE_DIR/uninstall.sh"
    cp -f "$TMP_DIR/config.example.env" "$BASE_DIR/config.example.env"
    cp -f "$TMP_DIR/S98theonebot" "$INIT_SCRIPT"
    chmod +x "$BASE_DIR/the-one-bot" "$BASE_DIR/uninstall.sh" "$INIT_SCRIPT"

    if [ ! -f "$CONF" ]; then
        _token="${TG_BOT_TOKEN:-}"
        _chat_id="${TG_CHAT_ID:-}"
        _proxy="${TG_PROXY:-}"

        if [ -z "$_token" ] || [ -z "$_chat_id" ]; then
            if [ ! -r /dev/tty ]; then
                echo "No TTY available. Pass TG_BOT_TOKEN and TG_CHAT_ID via environment variables." >&2
                exit 1
            fi
            echo ""
            echo "=== Initial configuration ==="
            [ -n "$_token" ] || prompt_read "Telegram Bot Token: " _token
            [ -n "$_chat_id" ] || prompt_read "Telegram Chat ID: " _chat_id
            if [ -z "${TG_PROXY+x}" ]; then
                prompt_read "Optional HTTP/HTTPS proxy URL (Enter to skip): " _proxy
            fi
        fi

        if [ -z "$_token" ] || [ -z "$_chat_id" ]; then
            echo "TG_BOT_TOKEN and TG_CHAT_ID are required." >&2
            exit 1
        fi

        cat > "$CONF" <<EOF
TG_BOT_TOKEN=$(quote_env_val "$_token")
TG_CHAT_ID=$(quote_env_val "$_chat_id")
DISABLE_IPV6=true
TG_PROXY=$(quote_env_val "$_proxy")
TG_ROUTE_MODE=auto
TG_FWMARK=''
TG_INTERFACES=''
DATA_DIR=$BASE_DIR/data
DISK_PATH=/opt
NET_POLL_INTERVAL=20
NET_OFFLINE_DEBOUNCE=90
NET_NOTIFY=true
NET_HISTORY_LIMIT=100
VPN_ENABLED=true
VPN_POLL_INTERVAL=15
VPN_DEBOUNCE=15
SERVICES_ENABLED=true
UPDATE_ENABLED=true
UPDATE_CHECK_INTERVAL=6
ENABLED_MODULES=system,netwatch
EOF
        chmod 600 "$CONF"
    else
        echo "Keeping existing config: $CONF"
    fi

    echo "Testing Telegram connection..."
    if ! "$BASE_DIR/the-one-bot" -config "$CONF" check; then
        echo "Warning: Telegram check failed. Edit $CONF and run: $INIT_SCRIPT start" >&2
        exit 1
    fi

    "$INIT_SCRIPT" start
    echo ""
    echo "Installed The One Bot $VERSION in $BASE_DIR"
    echo "Uninstall anytime: sh $BASE_DIR/uninstall.sh"
}

main "$@"
