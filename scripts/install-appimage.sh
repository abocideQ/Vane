#!/usr/bin/env bash
# Integrate a Vane AppImage into the current user's application menu:
# copies it to ~/.local/bin, extracts the Vane icon and creates a .desktop entry.
#
# Usage: bash scripts/install-appimage.sh ./Vane-linux-amd64.AppImage
set -euo pipefail

APPIMAGE="${1:-Vane-linux-amd64.AppImage}"
if [ ! -f "$APPIMAGE" ]; then
  echo "找不到 AppImage 文件: $APPIMAGE" >&2
  echo "用法: bash scripts/install-appimage.sh /path/to/Vane-linux-amd64.AppImage" >&2
  exit 1
fi

BIN_DIR="$HOME/.local/bin"
APP_DIR="$HOME/.local/share/applications"
ICON_DIR="$HOME/.local/share/icons/hicolor/256x256/apps"
TARGET="$BIN_DIR/Vane.AppImage"

mkdir -p "$BIN_DIR" "$APP_DIR" "$ICON_DIR"
install -m 755 "$APPIMAGE" "$TARGET"

# Extract the icon bundled at the AppDir root (vane.png) when possible.
if [ ! -f "$ICON_DIR/vane.png" ]; then
  tmpdir="$(mktemp -d)"
  if (cd "$tmpdir" && "$TARGET" --appimage-extract vane.png >/dev/null 2>&1) && [ -f "$tmpdir/squashfs-root/vane.png" ]; then
    install -m 644 "$tmpdir/squashfs-root/vane.png" "$ICON_DIR/vane.png"
  fi
  rm -rf "$tmpdir"
fi

rm -f "$APP_DIR/Vane.desktop"
cat > "$APP_DIR/Vane.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=Vane
Comment=Vane 极简智能代理
Exec="$TARGET" %U
Icon=$ICON_DIR/vane.png
Terminal=false
Categories=Network;
StartupWMClass=Vane
EOF

if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database "$APP_DIR" >/dev/null 2>&1 || true
fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then
  gtk-update-icon-cache -q -t -f "$HOME/.local/share/icons/hicolor" >/dev/null 2>&1 || true
fi

echo "已安装到应用菜单: Vane"
echo "  程序: $TARGET"
echo "  图标: $ICON_DIR/vane.png"
echo "  启动器: $APP_DIR/Vane.desktop"
echo "若无法直接运行，请安装 FUSE: sudo apt install libfuse2t64（Ubuntu 24.04）或 libfuse2"
