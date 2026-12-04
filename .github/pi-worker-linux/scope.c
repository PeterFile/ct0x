#define _GNU_SOURCE
#include <fcntl.h>
#include <linux/landlock.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <unistd.h>

static void fail(const char *operation) {
    perror(operation);
    exit(2);
}

static void allow_path(int fd, const char *path, uint64_t access) {
    struct landlock_path_beneath_attr rule = {
        .allowed_access = access,
        .parent_fd = open(path, O_PATH | O_CLOEXEC),
    };
    if (rule.parent_fd < 0)
        fail(path);
    if (syscall(SYS_landlock_add_rule, fd, LANDLOCK_RULE_PATH_BENEATH, &rule, 0) < 0)
        fail("landlock_add_rule path");
    close(rule.parent_fd);
}

static void allow_port(int fd, const char *value, uint64_t access) {
    char *end;
    unsigned long port = strtoul(value, &end, 10);
    if (end == value || *end || port < 1 || port > 65535) {
        fputs("invalid fixture port\n", stderr);
        exit(2);
    }
    struct landlock_net_port_attr rule = {.allowed_access = access, .port = port};
    if (syscall(SYS_landlock_add_rule, fd, LANDLOCK_RULE_NET_PORT, &rule, 0) < 0)
        fail("landlock_add_rule port");
}

int main(int argc, char **argv) {
    if (argc < 4)
        return 2;
    int control = strcmp(argv[1], "control") == 0;
    if (!control && strcmp(argv[1], "worker") != 0)
        return 2;
    long abi = syscall(SYS_landlock_create_ruleset, NULL, 0, LANDLOCK_CREATE_RULESET_VERSION);
    fprintf(stderr, "landlock_abi=%ld role=%s\n", abi, argv[1]);
    if (abi < 4) {
        fputs("Landlock ABI 4 is required for TCP scoping\n", stderr);
        return 2;
    }

    uint64_t read_tree = LANDLOCK_ACCESS_FS_EXECUTE | LANDLOCK_ACCESS_FS_READ_FILE |
        LANDLOCK_ACCESS_FS_READ_DIR;
    uint64_t write_tree = LANDLOCK_ACCESS_FS_WRITE_FILE | LANDLOCK_ACCESS_FS_TRUNCATE |
        LANDLOCK_ACCESS_FS_REMOVE_DIR | LANDLOCK_ACCESS_FS_REMOVE_FILE |
        LANDLOCK_ACCESS_FS_MAKE_DIR | LANDLOCK_ACCESS_FS_MAKE_REG | LANDLOCK_ACCESS_FS_MAKE_SYM |
        LANDLOCK_ACCESS_FS_MAKE_SOCK | LANDLOCK_ACCESS_FS_MAKE_FIFO | LANDLOCK_ACCESS_FS_REFER;
    struct landlock_ruleset_attr attr = {
        .handled_access_fs = read_tree | write_tree | LANDLOCK_ACCESS_FS_MAKE_CHAR |
            LANDLOCK_ACCESS_FS_MAKE_BLOCK,
        .handled_access_net = LANDLOCK_ACCESS_NET_BIND_TCP | LANDLOCK_ACCESS_NET_CONNECT_TCP,
    };
    int fd = syscall(SYS_landlock_create_ruleset, &attr,
                     offsetof(struct landlock_ruleset_attr, handled_access_net) + sizeof(attr.handled_access_net), 0);
    if (fd < 0)
        fail("landlock_create_ruleset");

    allow_path(fd, "/usr", read_tree);
    allow_path(fd, "/etc/ld.so.cache", LANDLOCK_ACCESS_FS_READ_FILE);
    allow_path(fd, "/etc/passwd", LANDLOCK_ACCESS_FS_READ_FILE);
    allow_path(fd, "/etc/group", LANDLOCK_ACCESS_FS_READ_FILE);
    allow_path(fd, "/etc/nsswitch.conf", LANDLOCK_ACCESS_FS_READ_FILE);
    allow_path(fd, "/dev/null", LANDLOCK_ACCESS_FS_READ_FILE | LANDLOCK_ACCESS_FS_WRITE_FILE);
    allow_path(fd, "/dev/urandom", LANDLOCK_ACCESS_FS_READ_FILE);
    allow_path(fd, "/probe/fixture/checkout", read_tree | (control ? 0 : write_tree));
    if (control) {
        allow_path(fd, "/opt/pi", read_tree);
        allow_path(fd, "/proc/self/cgroup", LANDLOCK_ACCESS_FS_READ_FILE);
        allow_path(fd, "/proc/self/maps", LANDLOCK_ACCESS_FS_READ_FILE);
        allow_path(fd, "/proc/self/statm", LANDLOCK_ACCESS_FS_READ_FILE);
        allow_path(fd, "/proc/stat", LANDLOCK_ACCESS_FS_READ_FILE);
        allow_path(fd, "/proc/sys/vm/mmap_min_addr", LANDLOCK_ACCESS_FS_READ_FILE);
        allow_path(fd, "/proc/sys/vm/overcommit_memory", LANDLOCK_ACCESS_FS_READ_FILE);
        allow_path(fd, "/probe/sources", LANDLOCK_ACCESS_FS_READ_DIR);
        allow_path(fd, "/probe/sources/delegated-tools.ts", LANDLOCK_ACCESS_FS_READ_FILE);
        allow_path(fd, "/probe/fixture/control", read_tree | write_tree);
        allow_path(fd, "/probe/fixture/protected/auth.json", LANDLOCK_ACCESS_FS_READ_FILE);
        allow_port(fd, argv[2], LANDLOCK_ACCESS_NET_CONNECT_TCP);
    } else {
        allow_path(fd, "/opt/go", read_tree);
        allow_path(fd, "/probe/sources/worker.py", LANDLOCK_ACCESS_FS_READ_FILE);
        allow_path(fd, "/probe/fixture/worker", read_tree | write_tree);
    }
    if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) < 0)
        fail("no_new_privs");
    if (syscall(SYS_landlock_restrict_self, fd, 0) < 0)
        fail("landlock_restrict_self");
    close(fd);
    execv(argv[3], &argv[3]);
    fail("execv");
}
