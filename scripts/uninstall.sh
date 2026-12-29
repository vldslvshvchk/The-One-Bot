#!/bin/sh
set -eu

# Clean uninstaller for The One Bot — leaves zero background jobs or leftovers.
# Usage:
#   sh /opt/the-one-bot/uninstall.sh [--purge]

BASE_DIR=/opt/the-one-bot
INIT_SCRIPT=/opt/etc/init.d/S98theonebot
PIDFILE=/var/run/theonebot.pid
LOG_GLOB=/opt/var/log/the-one-bot.log
PURGE=no

if [ "${1:-}" = "--purge" ]; then
    PURGE=yes
fi

if [ "$(id -u)" != "0" ]; then
    echo "Run as root." >&2
    exit 1
fi

if [ "$PURGE" != "yes" ]; then
    echo "The One Bot uninstall"
    echo "  1) Remove binary, init script, logs (keep config.env and data/)"
    echo "  2) Full removal including config.env and data/"
    echo "  0) Cancel"
    printf "Choice [0-2]: "
    read -r _ans
    case "$_ans" in
        1) PURGE=no ;;
        2) PURGE=yes ;;
        *) echo "Cancelled."; exit 0 ;;
    esac
fi

if [ -x "$INIT_SCRIPT" ]; then
    "$INIT_SCRIPT" stop >/dev/null 2>&1 || true
fi
for _p in $(ps w | grep "/opt/the-one-bot/the-one-bot" | grep -v grep | awk '{print $1}'); do
    kill -9 "$_p" 2>/dev/null || true
done

rm -f "$INIT_SCRIPT" "$PIDFILE" ${LOG_GLOB}* /tmp/the-one-bot* /opt/tmp/the-one-bot*
rm -rf /opt/tmp/theonebot-install.*

if [ "$PURGE" = "yes" ]; then
    rm -rf "$BASE_DIR"
    echo "The One Bot completely removed."
else
    rm -f "$BASE_DIR/the-one-bot" "$BASE_DIR/config.example.env" "$BASE_DIR"/.update-archive-*
    rm -rf "$BASE_DIR/.update-stage"
    echo "The One Bot removed. Saved config.env and data/ in $BASE_DIR"
fi
