@echo off
setlocal
cd /d "%~dp0" || exit /b 1
set "SHIPIPA_PREVIEW="
set "SHIPIPA_READY="
set "SHIPIPA_NATIVE_QA=1"
set "SHIPIPA_TEST_LOCK_TASK="
set "SHIPIPA_TEST_LOCK_MODE="
echo IPA Uploader 1.1.0 - offline Windows QA
echo Use a separate test desktop. Leave the four file dialogs alone.
for %%T in (ipa asc core desktop qa_windows) do (
  echo.
  echo === %%T ===
  "%~dp0%%T.exe" -test.v -test.count=1 -test.timeout=90s -test.skip=TestPreview
  if errorlevel 1 goto failed
)
echo.
echo Finished. Check the output for SKIP. A skipped check is unverified.
echo The native picker needs four PASS results. No Apple upload was made.
pause
exit /b 0
:failed
echo.
echo FAILED - review the first failing test above. No Apple upload was made.
pause
exit /b 1
