@echo off
REM Smoke test for unified FetchMoona server with Telegram webhook
REM This verifies that the server starts and the webhook endpoint is accessible

echo === FetchMoona Unified Smoke Test ===

REM Test 1: Build the binary
echo Building fetchmoona binary...
cd /d "%~dp0"
go build -o fetchmoona-test.exe ./cmd/fetchmoona
if errorlevel 1 (
    echo Build failed
    exit /b 1
)
echo Build successful

REM Test 2: Start server in background with test config
echo Starting server with test configuration...
set HOST=127.0.0.1
set PORT=18080
set APP_ENV=development
set TELEGRAM_BOT_TOKEN=test:123
set HMAC_KEYRING={"active":"MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="}
set HMAC_ACTIVE_KID=active
set ACCOUNTS_ENABLED=false

start /B fetchmoona-test.exe
set SERVER_PID=%ERRORLEVEL%

REM Wait for server to start
echo Waiting for server to start...
timeout /t 3 /nobreak >nul

REM Test 3: Check health endpoint
echo Testing health endpoint...
curl -s http://127.0.0.1:18080/health >nul 2>&1
if errorlevel 1 (
    echo Health endpoint not responding
) else (
    echo Health endpoint responding
)

REM Test 4: Check webhook endpoint exists
echo Testing Telegram webhook endpoint...
curl -s -o nul -w "%%{http_code}" -X POST http://127.0.0.1:18080/webhook/telegram >nul 2>&1
if errorlevel 1 (
    echo Webhook endpoint not accessible
) else (
    echo Webhook endpoint accessible
)

REM Test 5: Verify no second port is listening
echo Verifying no secondary Telegram port (8082) is listening...
curl -s --connect-timeout 1 http://127.0.0.1:8082/health >nul 2>&1
if errorlevel 1 (
    echo Port 8082 is not listening (correct)
) else (
    echo Port 8082 is still listening (should not be)
)

REM Cleanup
echo Cleaning up...
taskkill /F /IM fetchmoona-test.exe >nul 2>&1
del /F fetchmoona-test.exe >nul 2>&1

echo === Smoke Test Complete ===
