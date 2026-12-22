package plugin

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

// Landlock is the kernel's way for a program to give up access to files. The numbers are the
// same on every processor Percolate builds for.
const (
	sysCreateRuleset = 444
	sysAddRule       = 445
	sysRestrictSelf  = 446

	fsExecute   = 1 << 0
	fsWriteFile = 1 << 1
	fsReadFile  = 1 << 2
	fsReadDir   = 1 << 3
	// everything that creates or removes
	fsChange   = 1<<4 | 1<<5 | 1<<6 | 1<<7 | 1<<8 | 1<<9 | 1<<10 | 1<<11 | 1<<12
	fsTruncate = 1 << 14

	prSetDumpable   = 4
	prSetNoNewPrivs = 38
	openPath        = 0x200000 // O_PATH
)

// Protect stops other programs running as this user, plugins among them, from reading this
// process's memory and environment, where the keys are.
func Protect() {
	_, _, _ = syscall.Syscall(syscall.SYS_PRCTL, prSetDumpable, 0, 0)
}

// abi is the Landlock version, or 0 when the kernel has none.
func abi() int {
	v, _, errno := syscall.Syscall(sysCreateRuleset, 0, 0, 1)
	if errno != 0 {
		return 0
	}
	return int(v)
}

// Confined says whether this kernel can restrict plugins.
func Confined() bool { return abi() > 0 }

// confine limits this thread, and whatever it execs, to the listed places.
func confine(read, write []string) error {
	version := abi()
	if version == 0 {
		return errors.New("this kernel has no Landlock")
	}
	handled := uint64(fsExecute | fsWriteFile | fsReadFile | fsReadDir | fsChange)
	if version >= 2 {
		handled |= 1 << 13 // moving between folders
	}
	if version >= 3 {
		handled |= fsTruncate
	}
	attr := struct{ fs uint64 }{handled}
	ruleset, _, errno := syscall.Syscall(sysCreateRuleset, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if errno != 0 {
		return fmt.Errorf("landlock: %w", errno)
	}
	defer syscall.Close(int(ruleset))
	allow := func(path string, access uint64) error {
		fd, err := syscall.Open(path, openPath|syscall.O_CLOEXEC, 0)
		if errors.Is(err, syscall.ENOENT) {
			return nil
		}
		if err != nil {
			return err
		}
		defer syscall.Close(fd)
		var st syscall.Stat_t
		if err := syscall.Fstat(fd, &st); err != nil {
			return err
		}
		if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
			access &= fsExecute | fsWriteFile | fsReadFile | fsTruncate
		}
		rule := struct {
			access uint64
			fd     int32
		}{access & handled, int32(fd)}
		if _, _, errno := syscall.Syscall6(sysAddRule, ruleset, 1, uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 {
			return fmt.Errorf("landlock %s: %w", path, errno)
		}
		return nil
	}
	for _, p := range read {
		if err := allow(p, fsExecute|fsReadFile|fsReadDir); err != nil {
			return err
		}
	}
	for _, p := range write {
		if err := allow(p, handled); err != nil {
			return err
		}
	}
	runtime.LockOSThread() // the limits belong to this thread, which must be the one that execs
	if _, _, errno := syscall.Syscall(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0); errno != 0 {
		return errno
	}
	if _, _, errno := syscall.Syscall(sysRestrictSelf, ruleset, 0, 0); errno != 0 {
		return fmt.Errorf("landlock: %w", errno)
	}
	return nil
}

// Enter is the child's side of a run: it confines itself, then becomes the plugin.
//
//	percolate plugin-exec <program> <work folder> <confine: yes|no> [folder it may read ...]
func Enter(args []string) error {
	if len(args) < 3 {
		return errors.New("plugin-exec is run by the server")
	}
	program, work := args[0], args[1]
	if args[2] == "yes" {
		read := append([]string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc"}, args[3:]...)
		if err := confine(read, []string{work, "/dev/null", "/dev/urandom", "/dev/zero"}); err != nil {
			return err
		}
	}
	// nothing of the server's environment goes along: no keys, no database address
	env := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + work, "TMPDIR=" + work}
	if err := os.Chdir(work); err != nil {
		return err
	}
	return syscall.Exec(program, []string{program}, env)
}
