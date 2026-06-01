#!/usr/bin/env bash
# ============================================================
# deploy.sh — Push FetchMoona-go to VPS and run via Docker
# ============================================================
# Usage:
#   ./deploy.sh user@your-vps-ip
#   ./deploy.sh user@your-vps-ip /opt/fetchmoona
#
# Requirements:
#   - SSH key auth configured to VPS
#   - Docker + Docker Compose installed on VPS
#   - Run from Git Bash, WSL, or Linux terminal
# ============================================================

set -euo pipefail

# --- Args ---
VPS_HOST="${1:?Usage: ./deploy.sh user@host [remote_dir]}"
REMOTE_DIR="${2:-/opt/fetchmoona}"

# --- Config ---
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$SCRIPT_DIR"

echo "==> Deploying FetchMoona-go to $VPS_HOST:$REMOTE_DIR"

# --- Step 1: Create remote directory ---
echo "==> Creating remote directory..."
ssh "$VPS_HOST" "mkdir -p $REMOTE_DIR"

# --- Step 2: Sync source code ---
echo "==> Syncing source code via rsync..."
rsync -avz --delete \
  --exclude='.git/' \
  --exclude='*.exe' \
  --exclude='fetchmoona' \
  --exclude='downloads/' \
  --exclude='workspace/' \
  --exclude='.env' \
  --exclude='.env.*' \
  --exclude='coverage.out' \
  --exclude='.vscode/' \
  --exclude='.idea/' \
  "$PROJECT_DIR/" "$VPS_HOST:$REMOTE_DIR/"

# --- Step 3: Copy .env if it exists (first deploy only) ---
if [ -f "$PROJECT_DIR/.env" ]; then
  echo "==> Checking if .env exists on remote..."
  if ! ssh "$VPS_HOST" "test -f $REMOTE_DIR/.env"; then
    echo "==> Copying .env to remote (first deploy)..."
    scp "$PROJECT_DIR/.env" "$VPS_HOST:$REMOTE_DIR/.env"
  else
    echo "==> Remote .env exists, skipping (edit manually on VPS if needed)"
  fi
else
  echo "==> No local .env found. Create one on VPS: $REMOTE_DIR/.env"
fi

# --- Step 4: Build and run ---
echo "==> Building and starting container on VPS..."
ssh "$VPS_HOST" "cd $REMOTE_DIR && docker compose up -d --build"

# --- Step 5: Show status ---
echo ""
echo "==> Checking container status..."
ssh "$VPS_HOST" "cd $REMOTE_DIR && docker compose ps"

echo ""
echo "==> Deploy complete!"
echo "    API: http://$VPS_HOST:8080/health"
echo "    Logs: ssh $VPS_HOST 'cd $REMOTE_DIR && docker compose logs -f'"
echo "    Stop: ssh $VPS_HOST 'cd $REMOTE_DIR && docker compose down'"
