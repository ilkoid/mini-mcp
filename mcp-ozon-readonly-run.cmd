@echo off
REM mcp-ozon-readonly-run — secret wrapper (Windows) for mcp-ozon-readonly.
REM
REM Sources the canonical secrets file so the password never has to live in
REM ~\.zcode\cli\config.json alongside the provider keys, then runs the binary.
REM Used as the MCP `command` from ZCode.
REM
REM Override the secrets path with MCP_OZON_SECRETS if you keep it elsewhere.

if not defined MCP_OZON_SECRETS set "MCP_OZON_SECRETS=%USERPROFILE%\.config\mcp-ozon-readonly\env.cmd"

if exist "%MCP_OZON_SECRETS%" (
  call "%MCP_OZON_SECRETS%"
) else (
  echo mcp-ozon-readonly-run: warning: secrets file not found at %MCP_OZON_SECRETS% >&2
  echo (set PG_USER_PWD another way or create it) >&2
)

"%USERPROFILE%\bin\mcp-ozon-readonly.exe" %*