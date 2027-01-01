package provider

import (
	"os"
	"slices"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
)

type sessionProcess struct {
	dir *os.File
	exe os.FileInfo
}

type linuxSessionGroup struct {
	proc, init *os.File
	members    []sessionProcess
	captured   bool
	sealed     bool
}

func descriptorPath(file *os.File) string {
	return "/proc/self/fd/" + strconv.Itoa(int(file.Fd()))
}

func openSessionGroup(id domain.ProcessIdentity) (sessionGroup, error) {
	worker := "/proc/" + strconv.Itoa(id.PID)
	ns, err := os.Stat(worker + "/ns/pid")
	host, hostErr := os.Stat("/proc/self/ns/pid")
	if err != nil || hostErr != nil || os.SameFile(ns, host) {
		return nil, protocolError
	}
	proc, err := os.Open(worker + "/root/proc")
	if err != nil {
		return nil, err
	}
	g := &linuxSessionGroup{proc: proc}
	for _, pid := range []string{"1", "2"} {
		dir := descriptorPath(proc) + "/" + pid
		got, err := os.Stat(dir + "/ns/pid")
		if err != nil || !os.SameFile(ns, got) {
			g.release()
			return nil, protocolError
		}
		file, err := os.Open(dir)
		if err != nil {
			g.release()
			return nil, err
		}
		if pid == "1" {
			g.init = file
		} else {
			g.members = append(g.members, sessionProcess{dir: file})
		}
	}
	if !g.matches() {
		g.release()
		return nil, protocolError
	}
	return g, nil
}

func (g *linuxSessionGroup) entries() ([]string, error) {
	entries, err := os.ReadDir(descriptorPath(g.proc))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if n, err := strconv.Atoi(entry.Name()); err == nil && n > 0 {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

func (g *linuxSessionGroup) capture() {
	if g.captured {
		return
	}
	g.captured = true
	g.members[0].exe, _ = os.Stat(descriptorPath(g.members[0].dir) + "/exe")
	names, err := g.entries()
	if err != nil || len(names) > nativeIdleLimit+1 {
		return
	}
	for _, name := range names {
		if name == "1" || name == "2" {
			continue
		}
		dir, err := os.Open(descriptorPath(g.proc) + "/" + name)
		if err != nil {
			continue
		}
		exe, err := os.Stat(descriptorPath(dir) + "/exe")
		if err != nil {
			dir.Close()
			continue
		}
		g.members = append(g.members, sessionProcess{dir, exe})
	}
}

func sessionSignal(file *os.File, sig syscall.Signal) bool {
	return unix.PidfdSendSignal(int(file.Fd()), sig, nil, 0) == nil
}

func (g *linuxSessionGroup) size() int { return len(g.members) }

func (g *linuxSessionGroup) matches() bool {
	names, err := g.entries()
	if err != nil || len(names) != len(g.members)+1 || !sessionSignal(g.init, 0) {
		return false
	}
	for _, member := range g.members {
		if !sessionSignal(member.dir, 0) {
			return false
		}
		if g.captured {
			exe, err := os.Stat(descriptorPath(member.dir) + "/exe")
			if err != nil || member.exe == nil || !os.SameFile(exe, member.exe) {
				return false
			}
		}
	}
	return true
}

func (g *linuxSessionGroup) parked() bool {
	for _, member := range g.members {
		dir := descriptorPath(member.dir) + "/task/"
		tasks, err := os.ReadDir(dir)
		if err != nil || len(tasks) == 0 {
			return false
		}
		for _, task := range tasks {
			fields, err := processStat(dir + task.Name())
			if err != nil || fields[0] != "T" {
				return false
			}
		}
	}
	return g.matches()
}

func (g *linuxSessionGroup) park() bool {
	if !g.sealed {
		g.sealed = true
		g.members = slices.DeleteFunc(g.members, func(p sessionProcess) bool {
			if p.dir == g.members[0].dir || sessionSignal(p.dir, 0) {
				return false
			}
			p.dir.Close()
			return true
		})
	}
	if !g.matches() {
		return false
	}
	for _, member := range g.members {
		fields, err := processStat(descriptorPath(member.dir))
		if err != nil || fields[0] == "T" || fields[0] == "t" {
			return false
		}
	}
	stopped := 0
	for _, member := range g.members {
		if !sessionSignal(member.dir, syscall.SIGSTOP) {
			break
		}
		stopped++
	}
	deadline := time.Now().Add(50 * time.Millisecond)
	for stopped == len(g.members) {
		if g.parked() {
			return true
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	g.wake(stopped)
	return false
}

func (g *linuxSessionGroup) wake(count int) bool {
	for i := count - 1; i >= 0; i-- {
		if !sessionSignal(g.members[i].dir, syscall.SIGCONT) {
			g.kill()
			return false
		}
	}
	return true
}

func (g *linuxSessionGroup) resume() bool {
	return g.parked() && g.wake(len(g.members))
}

func (g *linuxSessionGroup) kill() {
	sessionSignal(g.init, syscall.SIGKILL)
}

func (g *linuxSessionGroup) release() {
	for _, member := range g.members {
		member.dir.Close()
	}
	if g.init != nil {
		g.init.Close()
	}
	g.proc.Close()
}

func (g *linuxSessionGroup) empty() bool {
	names, err := g.entries()
	return err == nil && len(names) == 0
}

func (g *linuxSessionGroup) close() bool {
	g.kill()
	deadline := time.Now().Add(time.Second)
	for {
		if g.empty() {
			g.release()
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
}
