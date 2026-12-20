//go:build windows

package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The AppContainer profile every confined command runs under
// (ADR-0019 §3). It is created once per user; the grants each policy
// needs are applied to its paths on every run and are idempotent.
const (
	profileName        = "NusaShell.Sandbox"
	profileDisplayName = "NusaShell sandbox"
	profileDescription = "Confines commands NusaShell runs for the skill builder (ADR-0019)."
)

// procThreadAttributeSecurityCapabilities is
// PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES, missing from x/sys.
const procThreadAttributeSecurityCapabilities = 0x00020009

// hresultAlreadyExists is HRESULT_FROM_WIN32(ERROR_ALREADY_EXISTS): the
// profile already exists and its SID must be derived by name.
const hresultAlreadyExists = 0x800700B7

// The access masks of ADR-0019 §3, from winnt.h.
const (
	fileGenericRead    = 0x00120089 // FILE_GENERIC_READ
	fileGenericWrite   = 0x00120116 // FILE_GENERIC_WRITE
	fileGenericExecute = 0x001200a0 // FILE_GENERIC_EXECUTE
	deleteRight        = 0x00010000 // DELETE
)

var userenv = windows.NewLazySystemDLL("userenv.dll")

// allApplicationPackages is S-1-15-2-1, ALL APPLICATION PACKAGES: the SID
// Windows grants its own trees to so every AppContainer can read them. A
// path whose DACL already covers the wanted rights for it needs no grant
// (ADR-0019 §7). Nil when the SID cannot be built.
var allApplicationPackages = func() *windows.SID {
	sid, err := windows.StringToSid("S-1-15-2-1")
	if err != nil {
		return nil
	}
	return sid
}()

var (
	procCreateAppContainerProfile                 = userenv.NewProc("CreateAppContainerProfile")
	procDeriveAppContainerSidFromAppContainerName = userenv.NewProc("DeriveAppContainerSidFromAppContainerName")
)

// sidAndAttributes mirrors SID_AND_ATTRIBUTES: one capability SID with its
// attributes, used both in CreateAppContainerProfile and in
// SECURITY_CAPABILITIES.
type sidAndAttributes struct {
	Sid        *windows.SID
	Attributes uint32
}

// securityCapabilities mirrors SECURITY_CAPABILITIES, the value of the
// PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES process attribute.
type securityCapabilities struct {
	AppContainerSid *windows.SID
	Capabilities    *sidAndAttributes
	CapabilityCount uint32
	Reserved        uint32
}

// Probe reports what this host can enforce: AppContainer when userenv.dll
// offers profile creation (Windows 8 and later).
func Probe() Capabilities {
	if procCreateAppContainerProfile.Find() == nil {
		return Capabilities{Available: true, Backend: "appcontainer", NetworkConfined: true}
	}
	return Capabilities{Reason: "this Windows has no AppContainer support"}
}

// Main is the `nusashell sandbox-exec` entry point on Windows. It reads
// PolicyEnv, grants the policy's paths to the AppContainer profile,
// removes PolicyEnv, resolves name on PATH, and launches it confined.
// It returns only on failure; on success it exits with the command's code.
func Main(args []string) error {
	if len(args) == 0 {
		return errors.New("sandbox: no command given")
	}
	raw := os.Getenv(PolicyEnv)
	if raw == "" {
		return fmt.Errorf("sandbox: %s is not set", PolicyEnv)
	}
	var policy Policy
	if err := json.Unmarshal([]byte(raw), &policy); err != nil {
		return fmt.Errorf("sandbox: cannot read the policy: %w", err)
	}
	if err := validatePolicy(policy); err != nil {
		return err
	}
	os.Unsetenv(PolicyEnv)
	name := args[0]
	path, err := exec.LookPath(name)
	if err != nil {
		return fmt.Errorf("sandbox: %s: %w", name, err)
	}

	sid, caps, err := appContainer()
	if err != nil {
		return err
	}
	defer windows.FreeSid(sid)
	defer windows.FreeSid(caps[0].Sid)

	for _, dir := range policy.ReadWrite {
		if err := grant(dir, sid, fileGenericRead|fileGenericWrite|fileGenericExecute|deleteRight, false); err != nil {
			return err
		}
	}
	for _, path := range policy.ReadOnly {
		if err := grant(path, sid, fileGenericRead|fileGenericExecute, true); err != nil {
			return err
		}
	}

	code, err := launch(path, args[1:], sid, caps)
	if err != nil {
		return err
	}
	os.Exit(int(code))
	return nil
}

// appContainer creates the profile on first use and returns its SID with
// the capability list the launch needs: internetClient, so a confined
// command may reach the network while AppContainer itself refuses
// loopback (ADR-0019 §3, §5). Both SIDs are OS-allocated; the caller frees
// them with FreeSid.
func appContainer() (*windows.SID, []sidAndAttributes, error) {
	name, err := windows.UTF16PtrFromString(profileName)
	if err != nil {
		return nil, nil, err
	}
	display, err := windows.UTF16PtrFromString(profileDisplayName)
	if err != nil {
		return nil, nil, err
	}
	desc, err := windows.UTF16PtrFromString(profileDescription)
	if err != nil {
		return nil, nil, err
	}
	// internetClient is S-1-15-3-1: SECURITY_APP_PACKAGE_AUTHORITY (15)
	// with subauthorities 3 and 1.
	var capSID *windows.SID
	appPackageAuthority := windows.SidIdentifierAuthority{Value: [6]byte{0, 0, 0, 0, 0, 15}}
	if err := windows.AllocateAndInitializeSid(&appPackageAuthority, 2, 3, 1, 0, 0, 0, 0, 0, 0, &capSID); err != nil {
		return nil, nil, fmt.Errorf("sandbox: cannot build the internetClient capability SID: %w", err)
	}
	caps := []sidAndAttributes{{Sid: capSID, Attributes: windows.SE_GROUP_ENABLED}}

	var sid *windows.SID
	hr, _, _ := procCreateAppContainerProfile.Call(
		uintptr(unsafe.Pointer(name)),
		uintptr(unsafe.Pointer(display)),
		uintptr(unsafe.Pointer(desc)),
		uintptr(unsafe.Pointer(&caps[0])),
		1,
		uintptr(unsafe.Pointer(&sid)),
	)
	if uint32(hr) == hresultAlreadyExists {
		hr, _, _ = procDeriveAppContainerSidFromAppContainerName.Call(
			uintptr(unsafe.Pointer(name)),
			uintptr(unsafe.Pointer(&sid)),
		)
	}
	if uint32(hr) != 0 {
		windows.FreeSid(capSID)
		return nil, nil, fmt.Errorf("sandbox: cannot create the AppContainer profile: HRESULT 0x%08x", uint32(hr))
	}
	return sid, caps, nil
}

// grant gives the container SID mask on path, adding one explicit allow
// ACE when no existing explicit ACE for the SID already covers every
// wanted bit and inheritance flag. Directories get inheritable ACEs so
// their children follow; a missing ReadOnly path is skipped.
func grant(path string, sid *windows.SID, mask windows.ACCESS_MASK, skipMissing bool) error {
	info, err := os.Stat(path)
	if err != nil {
		if skipMissing && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("sandbox: cannot access %s: %w", path, err)
	}
	inheritance := uint32(windows.NO_INHERITANCE)
	if info.IsDir() {
		inheritance = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("sandbox: cannot read the security descriptor of %s: %w", path, err)
	}
	var oldACL *windows.ACL
	if sd != nil {
		dacl, _, derr := sd.DACL()
		if derr != nil && !errors.Is(derr, windows.ERROR_OBJECT_NOT_FOUND) {
			return fmt.Errorf("sandbox: cannot read the DACL of %s: %w", path, derr)
		}
		oldACL = dacl
	}
	if aceCovers(oldACL, sid, mask, inheritance, false) ||
		aceCovers(oldACL, allApplicationPackages, mask, inheritance, true) {
		return nil
	}
	access := windows.EXPLICIT_ACCESS{
		AccessPermissions: mask,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       inheritance,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}
	// The SID is OS-allocated rather than Go memory, so Pin is a no-op;
	// it is kept to satisfy the TrusteeValue contract.
	var pinner runtime.Pinner
	pinner.Pin(sid)
	defer pinner.Unpin()
	newACL, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{access}, oldACL)
	if err != nil {
		return fmt.Errorf("sandbox: cannot build the ACL for %s: %w", path, err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, newACL, nil); err != nil {
		return fmt.Errorf("sandbox: cannot grant the sandbox access to %s: %w", path, err)
	}
	return nil
}

// aceCovers reports whether acl already holds an allow ACE for sid granting
// every bit of mask and every inheritance flag. allowInherited counts ACEs
// a parent propagated as well as explicit ones; without it only explicit
// ACEs count.
func aceCovers(acl *windows.ACL, sid *windows.SID, mask windows.ACCESS_MASK, inheritance uint32, allowInherited bool) bool {
	if acl == nil || sid == nil {
		return false
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil || ace == nil {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
			(!allowInherited && ace.Header.AceFlags&windows.INHERITED_ACE != 0) ||
			!aceMaskCovers(ace.Mask, mask) ||
			uint32(ace.Header.AceFlags)&inheritance != inheritance {
			continue
		}
		if windows.EqualSid((*windows.SID)(unsafe.Pointer(&ace.SidStart)), sid) {
			return true
		}
	}
	return false
}

// aceMaskCovers reports whether an ACE mask grants every bit of wanted on
// a file object. ACEs inherited from Windows' own trees often carry the
// generic bits — GENERIC_READ|GENERIC_EXECUTE stands for the expanded
// FILE_GENERIC_READ|FILE_GENERIC_EXECUTE — so the generic bits are mapped
// to their file rights before the comparison (ADR-0019 §7).
func aceMaskCovers(aceMask, wanted windows.ACCESS_MASK) bool {
	const genericBits = windows.GENERIC_READ | windows.GENERIC_WRITE | windows.GENERIC_EXECUTE | windows.GENERIC_ALL
	expanded := aceMask &^ genericBits
	if aceMask&windows.GENERIC_READ != 0 {
		expanded |= fileGenericRead
	}
	if aceMask&windows.GENERIC_WRITE != 0 {
		expanded |= fileGenericWrite
	}
	if aceMask&windows.GENERIC_EXECUTE != 0 {
		expanded |= fileGenericExecute
	}
	if aceMask&windows.GENERIC_ALL != 0 {
		expanded |= windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1FF
	}
	return expanded&wanted == wanted
}

// CanRead reports whether a policy naming path in ReadOnly can be honored
// on this host (ADR-0019 §7): the DACL already grants ALL APPLICATION
// PACKAGES read and execute — grant() then writes nothing — or this user
// may rewrite the DACL itself. A missing path cannot be honored.
func CanRead(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	inheritance := uint32(windows.NO_INHERITANCE)
	if info.IsDir() {
		inheritance = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	}
	if sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION); err == nil && sd != nil {
		if dacl, _, derr := sd.DACL(); derr == nil &&
			aceCovers(dacl, allApplicationPackages, fileGenericRead|fileGenericExecute, inheritance, true) {
			return true
		}
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return false
	}
	windows.CloseHandle(h)
	return true
}

// launch starts path with args as a suspended AppContainer process, puts
// it in a kill-on-close Job Object so canceling reaches every descendant,
// resumes it, and waits for it, returning its exit code.
func launch(path string, args []string, sid *windows.SID, caps []sidAndAttributes) (uint32, error) {
	appName, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	// cmd.exe parses its own command line, not the C runtime's rules
	// os/exec escapes for (ADR-0019 §3): its arguments go verbatim.
	line := windows.ComposeCommandLine(append([]string{path}, args...))
	if strings.EqualFold(filepath.Base(path), "cmd.exe") {
		line = windows.EscapeArg(path) + " " + strings.Join(args, " ")
	}
	cmdline, err := windows.UTF16PtrFromString(line)
	if err != nil {
		return 0, err
	}
	env, err := envBlock(os.Environ())
	if err != nil {
		return 0, err
	}

	secCaps := securityCapabilities{
		AppContainerSid: sid,
		Capabilities:    &caps[0],
		CapabilityCount: uint32(len(caps)),
	}

	// The confined child's stdin/stdout/stderr are this process's own
	// standard handles, passed through a handle-list attribute after being
	// marked inheritable. Invalid or absent handles are skipped.
	var inH, outH, errH windows.Handle
	var handles []windows.Handle
	for _, std := range []struct {
		which uint32
		dst   *windows.Handle
	}{
		{windows.STD_INPUT_HANDLE, &inH},
		{windows.STD_OUTPUT_HANDLE, &outH},
		{windows.STD_ERROR_HANDLE, &errH},
	} {
		h, err := windows.GetStdHandle(std.which)
		if err != nil || h == 0 || h == windows.InvalidHandle {
			continue
		}
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			continue
		}
		*std.dst = h
		handles = append(handles, h)
	}

	attributeList, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return 0, fmt.Errorf("sandbox: cannot allocate the process attribute list: %w", err)
	}
	defer attributeList.Delete()
	if err := attributeList.Update(procThreadAttributeSecurityCapabilities, unsafe.Pointer(&secCaps), unsafe.Sizeof(secCaps)); err != nil {
		return 0, fmt.Errorf("sandbox: cannot set the security capabilities: %w", err)
	}
	si := &windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb: uint32(unsafe.Sizeof(windows.StartupInfoEx{})),
		},
		ProcThreadAttributeList: attributeList.List(),
	}
	if len(handles) > 0 {
		if err := attributeList.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), uintptr(len(handles))*unsafe.Sizeof(handles[0])); err != nil {
			return 0, fmt.Errorf("sandbox: cannot set the standard-handle list: %w", err)
		}
		si.Flags |= windows.STARTF_USESTDHANDLES
		si.StdInput = inH
		si.StdOutput = outH
		si.StdErr = errH
	}

	// The Job Object exists before the child so a failure after the
	// assignment still reaps it through KILL_ON_JOB_CLOSE.
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("sandbox: cannot create the job object: %w", err)
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("sandbox: cannot configure the job object: %w", err)
	}

	pi := new(windows.ProcessInformation)
	err = windows.CreateProcess(appName, cmdline, nil, nil, true,
		windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_SUSPENDED,
		env, nil, &si.StartupInfo, pi)
	if err != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("sandbox: cannot start %s: %w", path, err)
	}
	terminate := func(err error) (uint32, error) {
		windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(pi.Thread)
		windows.CloseHandle(pi.Process)
		windows.CloseHandle(job)
		return 0, err
	}
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		return terminate(fmt.Errorf("sandbox: cannot assign the command to its job: %w", err))
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		return terminate(fmt.Errorf("sandbox: cannot resume the command: %w", err))
	}
	windows.CloseHandle(pi.Thread)

	event, err := windows.WaitForSingleObject(pi.Process, windows.INFINITE)
	if err != nil {
		windows.CloseHandle(pi.Process)
		windows.CloseHandle(job)
		return 0, fmt.Errorf("sandbox: cannot wait for %s: %w", path, err)
	}
	if event != windows.WAIT_OBJECT_0 {
		windows.CloseHandle(pi.Process)
		windows.CloseHandle(job)
		return 0, fmt.Errorf("sandbox: %s did not exit (wait event 0x%x)", path, event)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(pi.Process, &code); err != nil {
		windows.CloseHandle(pi.Process)
		windows.CloseHandle(job)
		return 0, fmt.Errorf("sandbox: cannot read the exit code of %s: %w", path, err)
	}
	windows.CloseHandle(pi.Process)
	windows.CloseHandle(job)
	return code, nil
}

// envBlock renders env as the double-null-terminated UTF-16 block
// CreateProcess expects under CREATE_UNICODE_ENVIRONMENT. The entries are
// sorted case-insensitively by name, the order Windows keeps its own
// environment in; an unsorted block fails the launch with
// ERROR_ENVVAR_NOT_FOUND.
func envBlock(env []string) (*uint16, error) {
	sorted := append([]string(nil), env...)
	sort.Slice(sorted, func(i, j int) bool {
		return strings.ToUpper(sorted[i]) < strings.ToUpper(sorted[j])
	})
	var u16 []uint16
	for _, pair := range sorted {
		s, err := windows.UTF16FromString(pair)
		if err != nil {
			return nil, err
		}
		u16 = append(u16, s...)
	}
	u16 = append(u16, 0)
	return &u16[0], nil
}
