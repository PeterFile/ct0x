#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <linux/audit.h>
#include <linux/filter.h>
#include <linux/landlock.h>
#include <linux/seccomp.h>
#include <poll.h>
#include <signal.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/prctl.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/un.h>
#include <termios.h>
#include <unistd.h>

static volatile sig_atomic_t resized;

static void on_winch(int sig) {
    (void)sig;
    resized = 1;
}

static int write_all(int fd, const void *buffer, size_t left) {
    const char *bytes = buffer;
    while (left) {
        ssize_t n = write(fd, bytes, left);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) return -1;
        left -= (size_t)n;
        bytes += n;
    }
    return 0;
}

static void emit(const char *text) {
    if (write_all(1, text, strlen(text)) != 0) _exit(13);
}

static int startup_failure(int fd, const char *stage, int code) {
    int cause = errno;
    char output[128];
    int bytes = snprintf(output, sizeof(output), "stage=%s errno=%d\n", stage, cause);
    if (bytes > 0) (void)write_all(fd, output, (size_t)bytes);
    return code;
}

static int install_landlock(void) {
    int abi = (int)syscall(SYS_landlock_create_ruleset, NULL, 0, LANDLOCK_CREATE_RULESET_VERSION);
    if (abi < 6) return -1;
    const __u64 read = LANDLOCK_ACCESS_FS_READ_FILE | LANDLOCK_ACCESS_FS_READ_DIR;
    const __u64 write = LANDLOCK_ACCESS_FS_WRITE_FILE | LANDLOCK_ACCESS_FS_MAKE_REG | (1ULL << 14);
    struct {
        __u64 filesystem;
        __u64 network;
        __u64 scope;
    } rights = {read | write | LANDLOCK_ACCESS_FS_EXECUTE | (1ULL << 15), 3, 3};
    int ruleset = (int)syscall(SYS_landlock_create_ruleset, &rights, sizeof(rights), 0);
    if (ruleset < 0) return -1;
    int cwd = open(".", O_PATH | O_CLOEXEC);
    if (cwd < 0) return -1;
    struct landlock_path_beneath_attr rule = {.allowed_access = read | write, .parent_fd = cwd};
    int add = (int)syscall(SYS_landlock_add_rule, ruleset, LANDLOCK_RULE_PATH_BENEATH, &rule, 0);
    close(cwd);
    if (add != 0 || prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) != 0) return -1;
    if (syscall(SYS_landlock_restrict_self, ruleset, 0) != 0) return -1;
    close(ruleset);
    return abi;
}

#define LD(word) BPF_STMT(BPF_LD | BPF_W | BPF_ABS, (word))
#define EQ(value, yes, no) BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, (value), (yes), (no))
#define RET(value) BPF_STMT(BPF_RET | BPF_K, (value))
#define ALLOW RET(SECCOMP_RET_ALLOW)
#define DENY RET(SECCOMP_RET_ERRNO | EPERM)
#define ALLOW_IF(value) EQ(value, 0, 1), ALLOW
#define KERNEL_TERMIOS2_SIZE 44
#define OWN_TCGETS2 _IOC(_IOC_READ, 'T', 0x2a, KERNEL_TERMIOS2_SIZE)
#define OWN_TCSETS2 _IOC(_IOC_WRITE, 'T', 0x2b, KERNEL_TERMIOS2_SIZE)

static int install_filter(void) {
    struct sock_filter filter[] = {
        LD(offsetof(struct seccomp_data, arch)),
        EQ(AUDIT_ARCH_X86_64, 1, 0), RET(SECCOMP_RET_KILL_PROCESS),
        LD(offsetof(struct seccomp_data, nr)),
        ALLOW_IF(SYS_read), ALLOW_IF(SYS_write), ALLOW_IF(SYS_openat), ALLOW_IF(SYS_close),
        ALLOW_IF(SYS_exit_group), ALLOW_IF(SYS_exit), ALLOW_IF(SYS_getpid), ALLOW_IF(SYS_getpgrp),
        ALLOW_IF(SYS_newfstatat), ALLOW_IF(SYS_fstat), ALLOW_IF(SYS_statx),
        ALLOW_IF(SYS_brk), ALLOW_IF(SYS_mmap), ALLOW_IF(SYS_munmap), ALLOW_IF(SYS_mprotect), ALLOW_IF(SYS_futex),
        ALLOW_IF(SYS_poll), ALLOW_IF(SYS_ppoll),
        ALLOW_IF(SYS_rt_sigaction), ALLOW_IF(SYS_rt_sigprocmask), ALLOW_IF(SYS_rt_sigreturn),
        ALLOW_IF(SYS_nanosleep), ALLOW_IF(SYS_clock_nanosleep), ALLOW_IF(SYS_restart_syscall),
        EQ(SYS_ioctl, 1, 0), DENY,
        LD(offsetof(struct seccomp_data, args[0])), EQ(0, 1, 0), DENY,
        LD(offsetof(struct seccomp_data, args[1])),
        ALLOW_IF(TCGETS), ALLOW_IF(TCSETS), ALLOW_IF(OWN_TCGETS2), ALLOW_IF(OWN_TCSETS2),
        ALLOW_IF(TIOCGWINSZ), ALLOW_IF(TIOCGPGRP),
        DENY,
    };
    struct sock_fprog program = {.len = (unsigned short)(sizeof(filter) / sizeof(filter[0])), .filter = filter};
    return (int)syscall(SYS_seccomp, SECCOMP_SET_MODE_FILTER, 0, &program);
}

static int denied_open(const char *path, int mode) {
    int fd = open(path, mode | O_CLOEXEC | O_NONBLOCK | O_NOCTTY);
    if (fd < 0) return errno;
    close(fd);
    return 0;
}

static void dimensions(const char *label) {
    struct winsize value = {0};
    char line[128];
    int result = ioctl(0, TIOCGWINSZ, &value);
    snprintf(line, sizeof(line), "%s rows=%u cols=%u ioctl=%d\n", label, value.ws_row, value.ws_col, result);
    emit(line);
}

static int network_denial(int family, const char *endpoint) {
    int fd = socket(family, SOCK_STREAM | SOCK_CLOEXEC, 0);
    if (fd < 0) return errno;
    if (family == AF_UNIX) {
        struct sockaddr_un addr = {.sun_family = AF_UNIX};
        snprintf(addr.sun_path, sizeof(addr.sun_path), "%s", endpoint);
        (void)connect(fd, (struct sockaddr *)&addr, sizeof(addr));
    }
    close(fd);
    return 0;
}

static int canary(const char *credential, const char *other_tty, const char *named_host_socket, int foreign) {
    struct stat meta;
    struct winsize size;
    int visible = stat(credential, &meta) == 0;
    int auth_read = denied_open(credential, O_RDONLY);
    int auth_write = denied_open(credential, O_WRONLY);
    int other_open = denied_open(other_tty, O_RDONLY);
    int ptmx_open = denied_open("/dev/ptmx", O_RDWR);
    int foreign_ioctl = ioctl(foreign, TIOCGWINSZ, &size) < 0 ? errno : 0;
    int fs_unix = network_denial(AF_UNIX, named_host_socket);
    int internet = network_denial(AF_INET, "");
    int spawn = fork() < 0 ? errno : 0;
    int hidden = getenv("AW_PTY_HOST_ONLY") == NULL;
    char report[300];
    snprintf(report, sizeof(report),
             "SCOPE visible=%d credential_read=%d credential_write=%d other_tty=%d ptmx=%d foreign_ioctl=%d named_ipc=%d internet=%d fork=%d clean_env=%d\n",
             visible, auth_read, auth_write, other_open, ptmx_open, foreign_ioctl, fs_unix, internet, spawn, hidden);
    emit(report);
    int out = open("private-output", O_CREAT | O_WRONLY | O_TRUNC, 0600);
    if (out < 0 || write_all(out, "ok", 2) != 0 || close(out) != 0) return -1;
    return visible && auth_read == EACCES && (auth_write == EACCES || auth_write == EROFS) && other_open == EACCES && ptmx_open == EACCES &&
           foreign_ioctl == EPERM && fs_unix == EPERM && internet == EPERM && spawn == EPERM && hidden ? 0 : -1;
}

int main(int argc, char **argv) {
    if (argc == 2 && strcmp(argv[1], "stock") == 0) {
        if (install_landlock() < 6) return 12;
        int blocked = denied_open("/dev/ptmx", O_RDWR);
        printf("stock helper order: PTMX errno=%d\n", blocked);
        return blocked == EACCES ? 0 : 16;
    }
    if (argc != 8) return 10;
    int ready = atoi(argv[2]);
    int permit = atoi(argv[3]);
    int foreign = atoi(argv[4]);
    int abi = install_landlock();
    if (abi < 6) return startup_failure(ready, "landlock", 12);
    if (install_filter() != 0) return startup_failure(ready, "seccomp", 12);
    struct termios setting;
    if (tcgetattr(0, &setting) != 0) return startup_failure(ready, "tcgetattr", 14);
    cfmakeraw(&setting);
    if (tcsetattr(0, TCSANOW, &setting) != 0) return startup_failure(ready, "tcsetattr", 14);
    struct sigaction on_signal = {.sa_handler = on_winch};
    sigemptyset(&on_signal.sa_mask);
    if (sigaction(SIGWINCH, &on_signal, NULL) != 0) return startup_failure(ready, "sigaction", 14);
    if (strcmp(argv[1], "unknown") == 0) signal(SIGHUP, SIG_IGN);
    char gate[48];
    int count = snprintf(gate, sizeof(gate), "landlock_abi=%d\n", abi);
    if (count <= 0 || write_all(ready, gate, (size_t)count) != 0) return 15;
    close(ready);
    char byte;
    if (read(permit, &byte, 1) != 1 || byte != 'P') return 124;
    close(permit);
    if (tcgetpgrp(0) != getpgrp()) return 16;
    emit("FIRST controlling=1\n");
    dimensions("INITIAL");
    if (strcmp(argv[1], "cancel") == 0) {
        for (;;) sleep(8);
    }
    if (strcmp(argv[1], "unknown") == 0) {
        close(0); close(1); close(2);
        sleep(1);
        return 7;
    }
    if (canary(argv[5], argv[6], argv[7], foreign) != 0) return 17;
    close(foreign);
    emit("\x1b[31mTASK SUCCEEDED\x1b[0m\n");
    const unsigned char expected[] = {'x', 0x1b, '[', 'A', 0xc3, 0xa9, '\n'};
    unsigned char input[sizeof(expected)];
    size_t used = 0;
    while (used < sizeof(input)) {
        if (resized) {
            resized = 0;
            dimensions("WINCH");
        }
        struct pollfd tty = {.fd = 0, .events = POLLIN};
        int ready_to_read = poll(&tty, 1, 100);
        if (ready_to_read == 0 || (ready_to_read < 0 && errno == EINTR)) continue;
        if (ready_to_read < 0) return 18;
        ssize_t n = read(0, input + used, sizeof(input) - used);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) return 18;
        used += (size_t)n;
    }
    if (memcmp(input, expected, sizeof(input))) return 19;
    emit("INPUT_HEX 781b5b41c3a90a\n");
    char block[4096];
    memset(block, '.', sizeof(block));
    for (int i = 0; i < 512; i++) {
        if (write_all(1, block, sizeof(block)) != 0) return 20;
    }
    emit("\nTAIL\n");
    return 0;
}
