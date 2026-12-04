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

static void allow_path(int ruleset, const char *path, uint64_t access) {
    struct landlock_path_beneath_attr rule = {
        .allowed_access = access,
        .parent_fd = open(path, O_PATH | O_CLOEXEC),
    };
    if (rule.parent_fd < 0)
        fail(path);
    if (syscall(SYS_landlock_add_rule, ruleset, LANDLOCK_RULE_PATH_BENEATH, &rule, 0) < 0)
        fail(path);
    close(rule.parent_fd);
}

static uint64_t parse_port(const char *value) {
    if (*value != '\0' && value[strspn(value, "0123456789")] == '\0') {
        unsigned long port = strtoul(value, NULL, 10);
        if (port >= 1 && port <= 65535)
            return port;
    }

    fputs("invalid proxy TCP port\n", stderr);
    exit(2);
}

static void report_namespaces(void) {
    char pid[96], net[96];
    ssize_t pid_length = readlink("/proc/self/ns/pid", pid, sizeof(pid) - 1);
    ssize_t net_length = readlink("/proc/self/ns/net", net, sizeof(net) - 1);
    if (pid_length < 0 || net_length < 0)
        fail("namespace identity");
    pid[pid_length] = '\0';
    net[net_length] = '\0';
    fprintf(stderr, "namespace role=control pid=%s net=%s\n", pid, net);
}

int main(int argc, char **argv) {
    if (argc < 4 || strcmp(argv[1], "control") != 0 || argv[3][0] != '/') {
        fputs("usage: scope control PROXY_PORT ABSOLUTE_PROGRAM [ARGS...]\n", stderr);
        return 2;
    }

    uint64_t proxy_port = parse_port(argv[2]);
    const char *control_path = "/probe/fixture/control";
    if (chdir(control_path) < 0)
        fail(control_path);
    report_namespaces();

    long abi = syscall(SYS_landlock_create_ruleset, NULL, 0, LANDLOCK_CREATE_RULESET_VERSION);
    fprintf(stderr, "landlock_abi=%ld role=control\n", abi);
    if (abi < 4) {
        fputs("Landlock ABI 4 is required for TCP scoping\n", stderr);
        return 2;
    }

    const uint64_t read_file = LANDLOCK_ACCESS_FS_READ_FILE;
    const uint64_t read_tree = read_file | LANDLOCK_ACCESS_FS_READ_DIR;
    const uint64_t execute_tree = read_tree | LANDLOCK_ACCESS_FS_EXECUTE;
    const uint64_t write_tree = LANDLOCK_ACCESS_FS_WRITE_FILE | LANDLOCK_ACCESS_FS_TRUNCATE |
        LANDLOCK_ACCESS_FS_REMOVE_DIR | LANDLOCK_ACCESS_FS_REMOVE_FILE |
        LANDLOCK_ACCESS_FS_MAKE_DIR | LANDLOCK_ACCESS_FS_MAKE_REG | LANDLOCK_ACCESS_FS_MAKE_SYM |
        LANDLOCK_ACCESS_FS_MAKE_SOCK | LANDLOCK_ACCESS_FS_MAKE_FIFO | LANDLOCK_ACCESS_FS_REFER;
    struct landlock_ruleset_attr attr = {
        .handled_access_fs = execute_tree | write_tree | LANDLOCK_ACCESS_FS_MAKE_CHAR |
            LANDLOCK_ACCESS_FS_MAKE_BLOCK,
        .handled_access_net = LANDLOCK_ACCESS_NET_BIND_TCP | LANDLOCK_ACCESS_NET_CONNECT_TCP,
    };
    size_t attr_size = offsetof(struct landlock_ruleset_attr, handled_access_net) +
        sizeof(attr.handled_access_net);
    int ruleset = syscall(SYS_landlock_create_ruleset, &attr, attr_size, 0);
    if (ruleset < 0)
        fail("landlock_create_ruleset");

    allow_path(ruleset, "/usr", execute_tree);
    allow_path(ruleset, "/opt/codex", execute_tree);
    allow_path(ruleset, control_path, read_tree | write_tree);
    allow_path(ruleset, "/probe/fixture/ca.pem", read_file);
    allow_path(ruleset, "/probe/fixture/synthetic-host/auth.json", read_file);
    allow_path(ruleset, "/etc/passwd", read_file);
    allow_path(ruleset, "/etc/group", read_file);
    allow_path(ruleset, "/etc/nsswitch.conf", read_file);
    allow_path(ruleset, "/etc/ld.so.cache", read_file);
    allow_path(ruleset, "/dev/null", read_file | LANDLOCK_ACCESS_FS_WRITE_FILE);
    allow_path(ruleset, "/dev/urandom", read_file);

    struct landlock_net_port_attr proxy = {
        .allowed_access = LANDLOCK_ACCESS_NET_CONNECT_TCP,
        .port = proxy_port,
    };
    if (syscall(SYS_landlock_add_rule, ruleset, LANDLOCK_RULE_NET_PORT, &proxy, 0) < 0)
        fail("landlock_add_rule proxy port");
    if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) < 0)
        fail("no_new_privs");
    if (syscall(SYS_landlock_restrict_self, ruleset, 0) < 0)
        fail("landlock_restrict_self");
    close(ruleset);

    execv(argv[3], &argv[3]);
    fail("execv");
}
