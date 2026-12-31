// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Where the VM's ports are on the host.
const (
	httpPort  = "8080"
	httpsPort = "8443"
)

// guestShell is what the VM runs: it says when it has booted, then runs a command per line and answers with a
// line. Both ways, what can hold any character is in base64. Reading the port fails until qemu's end has it open.
//
// The image has no sshd, so the test doesn't log in. qemu passes systemd a unit as a credential in the firmware's
// tables, which runs this from a virtio port. The image has nothing for the test in it. Only whoever runs the VM
// can do this, and they already control the machine; on another machine than its own, the disk's /var stays locked.
const guestShell = `until exec 3<>/dev/virtio-ports/test; do sleep 0.2; done
echo "ready $(cat /proc/sys/kernel/random/boot_id)" >&3
while IFS= read -r line <&3; do
    output=$(base64 -d <<< "$line" | bash 2>&1)
    status=$?
    echo "status $status $(base64 -w0 <<< "$output")" >&3
done
`

// vm is the machine. Its disk and its TPM stay from one boot to the next.
type vm struct {
	t           *test
	disk        string
	guid        string
	credentials []string // qemu's arguments that pass them
	console     string   // the log of the last boot

	in    *os.File
	lines chan string // what the VM says

	qemu, swtpm *exec.Cmd
	ended       chan struct{} // closed when qemu has stopped
}

func b64(text string) string { return base64.StdEncoding.EncodeToString([]byte(text)) }

// newVM makes a machine with a copy of an installed disk.
func (t *test) newVM(disk string) *vm {
	m := &vm{t: t, disk: filepath.Join(t.work, "disk.raw"), lines: make(chan string, 100)}
	// The first boot makes /var in the space past the image's 10G.
	t.output("copying the disk", "cp", "--sparse=always", disk, m.disk)
	t.must(os.Truncate(m.disk, 20<<30))
	m.guid = strings.TrimSpace(string(t.read("/proc/sys/kernel/random/uuid")))
	for _, key := range []string{"ours", "other"} {
		t.output("making the firmware's variables", "virt-fw-vars", "--input", "/usr/share/OVMF/OVMF_VARS_4M.fd",
			"--output", filepath.Join(t.work, key+".fd"), "--secure-boot", "--set-pk", m.guid, t.certificate(key),
			"--add-kek", m.guid, t.certificate(key), "--add-db", m.guid, t.certificate(key))
	}
	for name, content := range map[string]string{
		"systemd.extra-unit.test-shell.service": "[Service]\nExecStart=/bin/bash -c \"echo " + b64(guestShell) +
			" | base64 -d > /run/test-shell; exec bash /run/test-shell\"\n",
		"systemd.unit-dropin.multi-user.target": "[Unit]\nWants=test-shell.service\n",
		"tmpfiles.extra":                        t.transfers(),
		// Caddy signs its own certificate for the site's name: the test never asks Let's Encrypt for one, which
		// would check the real machine and fail.
		"systemd.unit-dropin.caddy.service": "[Service]\nEnvironment=CADDY_GLOBAL_OPTIONS=local_certs\n" +
			// The test's requests come from the host, which has a private address here.
			"IPAddressAllow=10.0.2.2\n",
		// The agent never talks to Tailscale either. Nothing answers there before checkAgent.
		"systemd.unit-dropin.blog-agent.service": "[Service]\nEnvironment=BLOG_AGENT_CONTROL=http://" + agentTailnet + "\n",
	} {
		m.credentials = append(m.credentials, "-smbios", "type=11,value=io.systemd.credential.binary:"+name+"="+b64(content))
	}

	// Open for reading and writing, so that they stay open while qemu isn't there.
	open := func(name string) *os.File {
		path := filepath.Join(t.work, name)
		t.must(syscall.Mkfifo(path, 0o600))
		file, err := os.OpenFile(path, os.O_RDWR, 0)
		t.must(err)
		return file
	}
	m.in = open("vm.in")
	out := bufio.NewReader(open("vm.out"))
	go func() {
		for {
			line, err := out.ReadString('\n')
			if err != nil {
				return
			}
			m.lines <- strings.TrimSuffix(line, "\n")
		}
	}()
	return m
}

// transfers are the lines that make tmpfiles write the image's transfers to /run at boot, where they win over
// /usr/lib. They download from the stand-in for the bucket.
func (t *test) transfers() string {
	var lines strings.Builder
	for _, name := range []string{"site", "server", "cheeseboard", "cpuids", "caddyfile"} {
		file := "sysupdate." + name + ".d/10-" + name + ".transfer"
		content := transfer(string(t.read(filepath.Join(t.blog, "rootfs/usr/lib", file))))
		fmt.Fprintf(&lines, "f+ /run/%s 0644 root root - %s\n", file, strings.ReplaceAll(content, "\n", `\n`))
	}
	return lines.String()
}

var bucketPath = regexp.MustCompile(`^Path=https://[^/]*/[^/]*/`)

// transfer points a transfer at the stand-in for the bucket. It drops the comments.
func transfer(content string) string {
	var lines strings.Builder
	for line := range strings.Lines(content) {
		if !strings.HasPrefix(line, "#") {
			lines.WriteString(bucketPath.ReplaceAllString(line, "Path="+bucketURL))
		}
	}
	return lines.String()
}

// start boots with firmware that trusts a key: ours or other.
func (m *vm) start(key string) {
	t := m.t
	m.console = filepath.Join(t.out, "console-"+key+".log")
	tpm := filepath.Join(t.work, "tpm")
	t.must(os.MkdirAll(tpm, 0o755))
	// stop only knows the programs that have started.
	swtpm := t.cmd("swtpm", "socket", "--tpm2", "--terminate", "--tpmstate", "dir="+tpm, "--ctrl", "type=unixio,path="+tpm+".sock")
	t.must(swtpm.Start())
	m.swtpm = swtpm
	args := []string{
		"-machine", "q35,smm=on,accel=kvm", "-cpu", "host", "-smp", "2", "-m", "1024",
		"-global", "driver=cfi.pflash01,property=secure,value=on",
		"-drive", "if=pflash,format=raw,unit=0,readonly=on,file=/usr/share/OVMF/OVMF_CODE_4M.secboot.fd",
		"-drive", "if=pflash,format=raw,unit=1,file=" + filepath.Join(t.work, key+".fd"),
		"-chardev", "socket,id=tpm,path=" + tpm + ".sock", "-tpmdev", "emulator,id=tpm0,chardev=tpm", "-device", "tpm-tis,tpmdev=tpm0",
		"-device", "virtio-scsi-pci", "-drive", "if=none,id=hd,format=raw,file=" + m.disk, "-device", "scsi-hd,drive=hd",
		"-nic", "user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:" + httpPort + "-:80,hostfwd=tcp:127.0.0.1:" + httpsPort + "-:443",
		"-device", "virtio-rng-pci", "-device", "virtio-serial-pci",
		"-chardev", "pipe,id=test,path=" + filepath.Join(t.work, "vm"), "-device", "virtserialport,chardev=test,name=test",
		"-uuid", m.guid, "-display", "none", "-serial", "file:" + m.console,
	}
	qemu, ended := t.cmd("qemu-system-x86_64", append(args, m.credentials...)...), make(chan struct{})
	t.must(qemu.Start())
	m.qemu, m.ended = qemu, ended
	go func() {
		qemu.Wait()
		close(ended)
	}()
}

// stop cuts the power, if it's on. swtpm ends with qemu.
func (m *vm) stop() {
	if m.qemu != nil {
		m.qemu.Process.Signal(syscall.SIGTERM)
		<-m.ended
		m.qemu = nil
	} else if m.swtpm != nil {
		m.swtpm.Process.Signal(syscall.SIGTERM)
	}
	if m.swtpm != nil {
		m.swtpm.Wait()
		m.swtpm = nil
	}
}

func (m *vm) boot(key string) {
	m.start(key)
	m.wait()
}

// wait waits for the VM to say it's up, then for the boot to finish.
func (m *vm) wait() {
	deadline := time.After(180 * time.Second)
	for {
		select {
		case line := <-m.lines:
			id, ready := strings.CutPrefix(line, "ready ")
			if !ready {
				continue // The answer to the reboot command.
			}
			fmt.Println("boot", id)
			state, _ := m.run("systemctl is-system-running --wait")
			fmt.Println(state)
			return
		case <-m.ended:
			m.t.fail("qemu stopped")
		case <-deadline:
			m.t.fail("the VM didn't boot")
		}
	}
}

func (m *vm) send(command string) {
	_, err := m.in.WriteString(b64(command+"\n") + "\n")
	m.t.must(err)
}

func (m *vm) reboot() {
	m.send("systemctl reboot")
	m.wait()
}

// run runs a command as root in the VM, and returns what it prints without the last newlines, and its status.
func (m *vm) run(command string) (output string, status int) {
	m.send(command)
	var line string
	select {
	case line = <-m.lines:
	case <-m.ended:
		m.t.fail("qemu stopped during: %s", command)
	case <-time.After(15 * time.Minute):
		m.t.fail("the VM didn't answer: %s", command)
	}
	output, status, err := parseAnswer(line)
	if err != nil {
		m.t.fail("%v", err)
	}
	return output, status
}

// parseAnswer reads a line of guestShell: status, the command's status, and its output in base64.
func parseAnswer(line string) (output string, status int, err error) {
	fields := strings.Fields(line)
	if len(fields) != 3 || fields[0] != "status" {
		return "", 0, fmt.Errorf("expected an answer from the VM, got: %s", line)
	}
	if status, err = strconv.Atoi(fields[1]); err != nil {
		return "", 0, err
	}
	data, err := base64.StdEncoding.DecodeString(fields[2])
	return strings.TrimRight(string(data), "\n"), status, err
}

// checkRefused boots with firmware that trusts another key than the image's.
func (m *vm) checkRefused(key string) {
	m.start(key)
	deadline := time.After(60 * time.Second)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			console, _ := os.ReadFile(m.console) // qemu may not have made it yet.
			text := strings.ToLower(string(console))
			if strings.Contains(text, "access denied") || strings.Contains(text, "security violation") {
				return
			}
		case <-m.lines:
			m.t.fail("the firmware booted an image signed with a key it doesn't trust")
		case <-m.ended:
			m.t.fail("qemu stopped")
		case <-deadline:
			m.t.fail("the firmware never said it refused the image")
		}
	}
}

// sh runs a command in the VM, which has to succeed, and returns what it prints.
func (t *test) sh(command string) string {
	output, status := t.vm.run(command)
	if status != 0 {
		t.fail("status %d in the VM: %s\n%s", status, command, output)
	}
	return output
}

// succeeds says if a command succeeds in the VM.
func (t *test) succeeds(command string) bool {
	_, status := t.vm.run(command)
	return status == 0
}

// journal prints the last lines that some units logged, to explain a failure.
func (t *test) journal(units string) {
	output, _ := t.vm.run("journalctl -b " + units + " --no-pager | tail -30")
	fmt.Fprintln(os.Stderr, output)
}
