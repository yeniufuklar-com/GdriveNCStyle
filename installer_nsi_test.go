package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strings"
	"testing"
	"time"
)

// repoRoot is the module root (the root package tests run with an isolated
// working directory, see TestMain, so the path comes from the test binary's
// source location instead).
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := goruntime.Caller(0)
	if !ok {
		t.Skip("cannot locate the repository")
	}
	return filepath.Dir(file)
}

const nsiRelPath = "build/windows/installer/project.nsi"

// nsiActiveLines returns the installer script without comment lines.
func nsiActiveLines(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot(t), filepath.FromSlash(nsiRelPath)))
	if err != nil {
		t.Fatalf("read %s: %v", nsiRelPath, err)
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") || strings.HasPrefix(trim, ";") {
			continue
		}
		out = append(out, trim)
	}
	return out
}

// The installer must no longer give every local user modify rights on a
// Program Files install; it removes the old broad grant and only grants (M)
// on the legacy data items that exist. A custom install folder outside
// Program Files keeps the old broad grant (the app uses the exe-dir layout
// there and must be able to write).
func TestInstallerNSI_NoBroadUsersGrant(t *testing.T) {
	lines := nsiActiveLines(t)
	joined := strings.Join(lines, "\n")

	// The ACL block: Call DetectProgramFilesInstall / ${If} $R0 == 1 /
	// ${Else} / ${EndIf}.
	start := strings.Index(joined, "Call ClassifyInstDir\n!insertmacro wails.setShellContext\n${If} $R0 == 1\n")
	if start < 0 {
		t.Fatal("ACL block is not guarded by ClassifyInstDir")
	}
	block := joined[start:]
	block = block[:strings.Index(block, "SectionEnd")]
	iCustom := strings.Index(block, "${ElseIf} $R0 == 0")
	iRefuse := strings.Index(block, "${Else}\nDetailPrint \"Kurulum klasörü bir sürücü kökü")
	if iCustom < 0 || iRefuse < iCustom {
		t.Fatalf("ACL block must be If $R0 == 1 / ElseIf $R0 == 0 / Else:\n%s", block)
	}
	pfBranch := block[:iCustom]
	customBranch := block[iCustom:iRefuse]
	refuseBranch := block[iRefuse:]
	if strings.Contains(refuseBranch, "icacls") || !strings.Contains(refuseBranch, "MessageBox") || !strings.Contains(refuseBranch, "/SD IDOK") {
		t.Errorf("drive/volume root or Program Files root must skip all ACL work and warn:\n%s", refuseBranch)
	}
	// The broad grant only for a folder that is ours (new, or holding this
	// app); a pre-existing foreign folder gets no grant and a warning.
	if !strings.Contains(customBranch, "${If} $InstDirOurs == 1\nDetailPrint") ||
		strings.Index(customBranch, "/grant *S-1-5-32-545:(OI)(CI)M") > strings.Index(customBranch, "${Else}") {
		t.Errorf("broad grant not limited to our own folder:\n%s", customBranch)
	}
	for _, want := range []string{
		"StrCpy $InstDirOurs 0\n${IfNot} ${FileExists} \"$INSTDIR\\*.*\"\nStrCpy $InstDirOurs 1",
		"${ElseIf} ${FileExists} \"$INSTDIR\\${PRODUCT_EXECUTABLE}\"\nStrCpy $InstDirOurs 1",
		"${Else}\nCall IsRecordedInstallLocation\n${If} $R0 == 1\nStrCpy $InstDirOurs 1",
		"ReadRegStr $R1 HKLM \"${UNINST_KEY}\" \"InstallLocation\"",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("InstDirOurs detection lacks %q", want)
		}
	}
	// uninstall.exe proves nothing (every NSIS app has one).
	own := joined[strings.Index(joined, "StrCpy $InstDirOurs 0"):]
	own = own[:strings.Index(own, "!insertmacro wails.setShellContext")]
	if strings.Contains(strings.ToLower(own), "uninstall.exe") {
		t.Errorf("ownership must not be inferred from uninstall.exe:\n%s", own)
	}
	// Program Files branch: /remove:g and grants only in our own folder.
	if !strings.Contains(pfBranch, "${If} $InstDirOurs == 1\nExecWait 'icacls \"$INSTDIR\" /remove:g") ||
		strings.Index(pfBranch, "/remove:g") > strings.Index(pfBranch, "${Else}") ||
		strings.Index(pfBranch, "GrantLegacyDataItems") > strings.Index(pfBranch, "${Else}") ||
		!strings.Contains(pfBranch[strings.Index(pfBranch, "${Else}"):], "MessageBox") {
		t.Errorf("Program Files branch must touch ACLs only in our own folder:\n%s", pfBranch)
	}
	// Ambiguous path spellings are refused.
	for _, want := range []string{
		"StrCpy $R5 $R4 4\n${If} $R5 == \"\\\\?\\\"\nStrCpy $R0 2",
		"${If} $R9 == \"~\"\n${OrIf} $R9 == \"/\"\nStrCpy $R0 2",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("path refusal lacks %q", want)
		}
	}
	// Forbidden folders: refused on the directory page and again (also for
	// silent installs) at the start of the install section.
	for _, want := range []string{
		"Function .onVerifyInstDir\nCall ClassifyInstDir\n${If} $R0 == 2\nAbort",
		"Section\n",
		"!insertmacro RefuseIfInstDirUnder \"$WINDIR\"",
		"!insertmacro RefuseIfInstDirIs \"$SYSDIR\"",
		"!insertmacro RefuseIfInstDirIs \"$PROFILE\"",
		"${GetParent} \"$PROFILE\" $R9",
		"!insertmacro RefuseIfInstDirIs \"$DOCUMENTS\"",
		"!insertmacro RefuseIfInstDirIs \"$DESKTOP\"",
		"!insertmacro RefuseIfInstDirIs \"$TEMP\"",
		"ReadEnvStr $R9 \"ProgramData\"",
		"!insertmacro DefineClassifyInstDir \"un.\"",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("folder rules lack %q", want)
		}
	}
	sec := joined[strings.Index(joined, "Section\n"):]
	if !strings.HasPrefix(sec, "Section\nSetShellVarContext current\nCall ClassifyInstDir\n${If} $R0 == 2\nMessageBox MB_OK|MB_ICONSTOP") ||
		!strings.Contains(sec[:600], "/SD IDOK\nAbort") {
		t.Errorf("install section does not refuse forbidden folders first:\n%s", sec[:400])
	}
	// Uninstaller: generic names only in our own folder.
	un := joined[strings.Index(joined, "Section \"uninstall\""):]
	if !strings.Contains(un, "Call un.ClassifyInstDir\nStrCpy $UninstDirOurs 0\n${If} $R0 != 2\n${AndIf} ${FileExists} \"$INSTDIR\\${PRODUCT_EXECUTABLE}\"\nStrCpy $UninstDirOurs 1") {
		t.Error("uninstaller does not detect its own folder")
	}
	if !strings.Contains(un, "${If} $UninstDirOurs == 1\n!insertmacro DeleteLegacyDataItems") ||
		!strings.Contains(un, "${If} $UninstDirOurs == 1\nRMDir /r \"$INSTDIR\\lang\"") {
		t.Error("uninstaller deletes generic names outside its own folder")
	}
	ul := strings.Split(un, "\n")
	for i, l := range ul {
		if (strings.HasPrefix(l, "RMDir /r \"$INSTDIR\\") || l == "!insertmacro DeleteLegacyDataItems") &&
			(i == 0 || ul[i-1] != "${If} $UninstDirOurs == 1") {
			t.Errorf("unguarded in the uninstaller: %s", l)
		}
	}

	const removeLine = `ExecWait 'icacls "$INSTDIR" /remove:g *S-1-5-32-545 /T /C /Q'`
	const broadLine = `ExecWait 'icacls "$INSTDIR" /grant *S-1-5-32-545:(OI)(CI)M /T'`
	if !strings.Contains(pfBranch, removeLine) || !strings.Contains(pfBranch, "!insertmacro GrantLegacyDataItems") {
		t.Errorf("Program Files branch lacks /remove:g + narrow grants:\n%s", pfBranch)
	}
	if strings.Contains(pfBranch, "/grant *S-1-5-32-545:(OI)") {
		t.Errorf("Program Files branch still grants broadly:\n%s", pfBranch)
	}
	if !strings.Contains(customBranch, broadLine) || strings.Contains(customBranch, "/remove:g") {
		t.Errorf("custom-folder branch must keep exactly the old broad grant:\n%s", customBranch)
	}
	// Nowhere else: no other broad grant, no /remove:g, no ACL on the exe.
	if strings.Count(joined, "/remove:g") != 1 {
		t.Error("/remove:g must only appear in the Program Files branch")
	}
	broad := regexp.MustCompile(`(?i)icacls\s+"\$INSTDIR"\s+/grant\b`)
	if n := len(broad.FindAllString(joined, -1)); n != 1 {
		t.Errorf("%d broad grants on $INSTDIR, want only the custom-folder one", n)
	}
	for _, l := range lines {
		if strings.Contains(strings.ToLower(l), "icacls") && strings.Contains(l, "${PRODUCT_EXECUTABLE}") {
			t.Errorf("ACL change on the program file: %s", l)
		}
	}
	// Program Files detection: both roots, whole folder names.
	for _, want := range []string{
		`!insertmacro CheckInstDirUnderRoot "$PROGRAMFILES64"`,
		`!insertmacro CheckInstDirUnderRoot "$PROGRAMFILES32"`,
		`StrCpy $R1 "${ROOT}\"`,
		`StrCpy $R3 "$R4\" $R2`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("Program Files detection lacks %q", want)
		}
	}
	// The finish page never starts the app with the installer's admin token.
	if strings.Contains(joined, `!define MUI_FINISHPAGE_RUN "$INSTDIR`) {
		t.Error("finish page still runs the app elevated")
	}
	if !strings.Contains(joined, "!define MUI_FINISHPAGE_RUN_FUNCTION LaunchAppAsUser") ||
		!strings.Contains(joined, `Exec '"$WINDIR\explorer.exe" "$INSTDIR\${PRODUCT_EXECUTABLE}"'`) {
		t.Error("finish page does not de-elevate through explorer.exe")
	}
	if !strings.Contains(joined, `ExecWait 'icacls "$INSTDIR\${NAME}" /grant *S-1-5-32-545:(M) /T /C /Q'`) {
		t.Error("narrow (M) grant on legacy data items missing")
	}
	// Every migrated item is granted (so the app can delete it after the
	// migration) and every one is cleaned up on uninstall.
	for _, item := range []string{"config.json", "accounts.json", "credentials.json", "tokens", ".master_key",
		"favorites.json", "remote_profiles.json", "known_hosts.json",
		"nc_shares.json", "nc_weblink_archive.json", "ncshare_cert.pem", "ncshare_key.pem", "tsnet-state",
		"queue.db", "queue.db-wal", "queue.db-shm"} {
		if !strings.Contains(joined, `!insertmacro GrantLegacyDataItem "`+item+`"`) {
			t.Errorf("no narrow grant for legacy item %s", item)
		}
		del := `Delete "$INSTDIR\` + item + `"`
		if item == "tokens" || item == "tsnet-state" {
			del = `RMDir /r "$INSTDIR\` + item + `"`
		}
		if !strings.Contains(joined, del) {
			t.Errorf("uninstall does not remove legacy item %s", item)
		}
	}
	for _, want := range []string{
		`!define REQUEST_EXECUTION_LEVEL "admin"`,
		`InstallDir "$PROGRAMFILES64\GDriveTools"`,
		`RMDir /r "$LOCALAPPDATA\GDriveTools"`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("installer script lacks %q", want)
		}
	}
	// "clean all" must remove the per-user data dir of the current user,
	// not only the all-users (ProgramData) one.
	clean := joined[strings.Index(joined, "clean_all:"):strings.Index(joined, "keep_settings:")]
	if !strings.Contains(clean, "SetShellVarContext current\n!insertmacro DeleteUserDataDirs") {
		t.Error("clean_all does not delete the current user's %LOCALAPPDATA%\\GDriveTools")
	}
	// "keep settings" never deletes data: neither the per-user folder nor
	// the legacy copies in $INSTDIR (that is the app's job after verifying).
	keep := joined[strings.Index(joined, "keep_settings:"):strings.Index(joined, "remove_core_files:")]
	if strings.Contains(keep, "DeleteLegacyDataItems") || strings.Contains(keep, "DeleteUserDataDirs") || strings.Contains(keep, "Delete ") || strings.Contains(keep, "RMDir") {
		t.Errorf("keep_settings deletes data:\n%s", keep)
	}
	// A silent uninstall (/S) keeps the settings.
	if !strings.Contains(joined, "/SD IDYES IDYES keep_settings IDNO clean_all") {
		t.Error("uninstall question has no silent default to keep the settings")
	}
	// Root detection: drive root, UNC share root and the Program Files
	// roots themselves are refused; a Program Files root needs a subfolder.
	for _, want := range []string{
		"${If} $R5 <= 2\nStrCpy $R0 2",
		"${If} $R7 <= 3\nStrCpy $R0 2",
		"${If} $R4 == \"${ROOT}\"\nStrCpy $R0 2",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("root detection lacks %q", want)
		}
	}
}

func TestInstallerNSI_UpgradeStopsAndRestartsRunningService(t *testing.T) {
	lines := nsiActiveLines(t)
	joined := strings.Join(lines, "\n")

	for _, want := range []string{
		"Var ShareServiceWasRunning",
		`!define SHARE_SERVICE_NAME "GDriveToolsShareService"`,
		"Function QueryShareServiceState",
		"advapi32::OpenSCManagerW",
		"advapi32::OpenServiceW",
		"advapi32::QueryServiceStatus",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("NSIS upgrade service lifecycle missing %q", want)
		}
	}

	// block returns the script from head up to the next end line.
	block := func(head, end string) string {
		i := strings.Index(joined, head)
		if i < 0 {
			t.Fatalf("installer script lacks %q", head)
		}
		j := strings.Index(joined[i:], end)
		if j < 0 {
			t.Fatalf("%q is not closed by %q", head, end)
		}
		return joined[i : i+j]
	}
	inOrder := func(name, body string, wants ...string) {
		rest := body
		for _, want := range wants {
			i := strings.Index(rest, want)
			if i < 0 {
				t.Errorf("%s: missing (or out of order) %q in:\n%s", name, want, body)
				return
			}
			rest = rest[i+len(want):]
		}
	}

	// The running service is remembered and stopped, then the app is closed:
	// a polite taskkill first and, unless it reports "no such process" (128),
	// a forced one. nsExec::Exec keeps taskkill's output out of the log.
	inOrder("StopRunningAppsForUpgrade", block("Function StopRunningAppsForUpgrade", "FunctionEnd"),
		"Call QueryShareServiceState",
		"${If} $R0 == 4",
		"${OrIf} $R0 == 2",
		"StrCpy $ShareServiceWasRunning 1",
		`nsExec::ExecToLog '"$SYSDIR\sc.exe" stop ${SHARE_SERVICE_NAME}'`,
		`nsExec::Exec '"$SYSDIR\taskkill.exe" /IM ${PRODUCT_EXECUTABLE}'`,
		"${If} $R7 == 128",
		"${Else}",
		`nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM ${PRODUCT_EXECUTABLE}'`,
		"${EndIf}",
	)
	inOrder("-RestartService", block(`Section "-RestartService"`, "SectionEnd"),
		"${If} $ShareServiceWasRunning == 1",
		`nsExec::ExecToLog '"$SYSDIR\sc.exe" start ${SHARE_SERVICE_NAME}'`,
	)

	secStart := strings.Index(joined, "Section\n")
	secEnd := strings.Index(joined[secStart:], "SectionEnd") + secStart
	installSec := joined[secStart:secEnd]
	callStopIdx := strings.Index(installSec, "Call StopRunningAppsForUpgrade")
	filesIdx := strings.Index(installSec, "!insertmacro wails.files")
	if callStopIdx < 0 || filesIdx < 0 || callStopIdx > filesIdx {
		t.Errorf("StopRunningAppsForUpgrade must run inside Section before !insertmacro wails.files (callStop=%d files=%d)", callStopIdx, filesIdx)
	}

	restartIdx := strings.Index(joined, `Section "-RestartService"`)
	if restartIdx < secEnd {
		t.Errorf("Section \"-RestartService\" must appear after main install SectionEnd")
	}
}

// When makensis is installed, a TEMP COPY of the installer is compiled into a
// temp output file to prove the script still compiles. Nothing under
// build/bin is read or written.
func TestInstallerNSI_CompilesWithMakensis(t *testing.T) {
	// Opt-in: on Linux makensis is usually a wine wrapper that runs in the
	// user's wine prefix and takes tens of seconds.
	if os.Getenv("GDT_TEST_MAKENSIS") != "1" {
		t.Skip("set GDT_TEST_MAKENSIS=1 to compile a temp copy of the installer with makensis")
	}
	makensis, err := exec.LookPath("makensis")
	if err != nil {
		t.Skip("makensis not installed")
	}
	root := repoRoot(t)
	tmp := t.TempDir()
	instDir := filepath.Join(tmp, "build", "windows", "installer")
	mustMkdir := func(p string) {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	copyFile := func(src, dst string) {
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		mustMkdir(filepath.Dir(dst))
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustMkdir(instDir)

	outFile := filepath.Join(tmp, "out", "test-setup.exe")
	mustMkdir(filepath.Dir(outFile))
	nsi, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(nsiRelPath)))
	if err != nil {
		t.Fatal(err)
	}
	outRe := regexp.MustCompile(`(?m)^OutFile .*$`)
	if !outRe.Match(nsi) {
		t.Fatal("OutFile line not found")
	}
	nsi = outRe.ReplaceAll(nsi, []byte(`OutFile "`+outFile+`"`))
	if bytes.Contains(nsi, []byte(`bin\${INFO_PROJECTNAME}`)) {
		t.Fatal("OutFile still points into build/bin")
	}
	if err := os.WriteFile(filepath.Join(instDir, "project.nsi"), nsi, 0o644); err != nil {
		t.Fatal(err)
	}
	copyFile(filepath.Join(root, "build", "windows", "installer", "wails_tools.nsh"), filepath.Join(instDir, "wails_tools.nsh"))
	copyFile(filepath.Join(root, "build", "windows", "icon.ico"), filepath.Join(tmp, "build", "windows", "icon.ico"))
	langs, _ := filepath.Glob(filepath.Join(root, "lang", "lang_*.json"))
	if len(langs) == 0 {
		t.Fatal("no lang files")
	}
	for _, l := range langs {
		copyFile(l, filepath.Join(tmp, "lang", filepath.Base(l)))
	}
	// Placeholders for the binaries the installer packs.
	// (The script falls back to ..\..\bin\GDriveTools.exe relative to the
	// installer folder, i.e. <tmp>/build/bin inside this temp tree.)
	dummyExe := filepath.Join(tmp, "build", "bin", "GDriveTools.exe")
	mustMkdir(filepath.Dir(dummyExe))
	if err := os.WriteFile(dummyExe, []byte("MZ placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustMkdir(filepath.Join(instDir, "tmp"))
	if err := os.WriteFile(filepath.Join(instDir, "tmp", "MicrosoftEdgeWebview2Setup.exe"), []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, makensis, "-V2", "-DARG_WAILS_AMD64_BINARY="+dummyExe, "project.nsi")
	cmd.Dir = instDir
	// A wine-based makensis must not register menu entries/launchers in the
	// real ~/.local (winemenubuilder disabled); HOME is kept because such
	// wrappers locate makensis.exe and their prefix through it.
	cmd.Env = append(os.Environ(), "WINEDLLOVERRIDES=winemenubuilder.exe=d", "WINEDEBUG=-all")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("makensis failed: %v\n%s", err, out)
	}
	if fi, err := os.Stat(outFile); err != nil || fi.Size() == 0 {
		t.Fatalf("no installer produced at %s (%v)\n%s", outFile, err, out)
	}
}
