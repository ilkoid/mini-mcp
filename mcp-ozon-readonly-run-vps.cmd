@echo off
REM mcp-ozon-readonly-run-vps — shared-VPS wrapper (multi-analyst, Windows).
REM
REM Sources secrets from the E: deployment drive, runs the binary from
REM %PUBLIC%\bin. Override paths with MCP_OZON_BIN / MCP_OZON_SECRETS.
REM Default PGHOST/PGPORT point at the deployment endpoint so bare-console
REM selftests work without extra env.

if not defined MCP_OZON_BIN    set "MCP_OZON_BIN=%PUBLIC%\bin\mcp-ozon-readonly.exe"
if not defined MCP_OZON_SECRETS set "MCP_OZON_SECRETS=E:\ARM_AI\.config\mcp-ozon-readonly\env.cmd"

if exist "%MCP_OZON_SECRETS%" (
  call "%MCP_OZON_SECRETS%"
) else (
  echo mcp-ozon-readonly-run: warning: secrets file not found at %MCP_OZON_SECRETS% >&2
)

if not defined PGHOST set "PGHOST=10.120.24.155"
if not defined PGPORT set "PGPORT=5432"

"%MCP_OZON_BIN%" %*