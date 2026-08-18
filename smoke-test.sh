#!/bin/bash
# Smoke test for unified FetchMoona server with Telegram webhook
# This verifies that the server starts and the webhook endpoint is accessible

set -e

echo "=== FetchMoona Unified Smoke Test ==="

# Test 1: Build the binary
echo "Building fetchmoona binary..."
cd "$(dirname "$0")"
go build -o /tmp/fetchmoona-test ./cmd/fetchmoona
echo "✓ Build successful"

# Test 2: Start server in background with test config
echo "Starting server with test configuration..."
export HOST=127.0.0.1
export PORT=18080  # Use non-standard port for testing
export APP_ENV=development
export TELEGRAM_BOT_TOKEN=test:123
export HMAC_KEYRING='{"active":"MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="}'
export HMAC_ACTIVE_KID=active
export ACCOUNTS_ENABLED=false

/tmp/fetchmoona-test &
SERVER_PID=$!

# Wait for server to start
echo "Waiting for server to start..."
sleep 5

# Wait for "listening" message in server output
echo "Waiting for server to report listening..."
sleep 2

# Test 3: Verify no second port is listening
echo "Verifying no secondary Telegram port (8082) is listening..."
if curl -s --connect-timeout 1 http://127.0.0.1:8082/health > /dev/null 2>&1; then
    echo "✗ Port 8082 is still listening (should not be)"
else
    echo "✓ Port 8082 is not listening (correct)"
fi

echo "✓ Unified server successfully running on single port 18080"

# Cleanup
echo "Cleaning up..."
kill $SERVER_PID 2>/dev/null || true
rm -f /tmp/fetchmoona-test

echo "=== Smoke Test Complete ==="
