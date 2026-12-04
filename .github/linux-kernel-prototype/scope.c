#define _GNU_SOURCE
#include <fcntl.h>
#include <linux/landlock.h>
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

static void allow(int fd, const char *path, unsigned long long access) {
    struct landlock_path_beneath_attr rule = {
        .allowed_access = access,
        .parent_fd = open(path, O_PATH | O_CLOEXEC),
    };
    if (rule.parent_fd < 0)
        fail(path);
    if (syscall(SYS_landlock_add_rule, fd, LANDLOCK_RULE_PATH_BENEATH, &rule, 0) < 0)
        fail("landlock_add_rule");
    close(rule.parent_fd);
}

int main(int argc, char **argv) {
    if (argc < 3)
        return 2;
    long abi = syscall(SYS_landlock_create_ruleset, NULL, 0, LANDLOCK_CREATE_RULESET_VERSION);
    printf("landlock_abi=%ld mode=%s\n", abi, argv[1]);
    fflush(stdout);
    if (abi < 3) {
        fputs("Landlock ABI 3 is required for filesystem truncation protection\n", stderr);
        return 2;
    }

    unsigned long long read_tree = LANDLOCK_ACCESS_FS_EXECUTE | LANDLOCK_ACCESS_FS_READ_FILE |
        LANDLOCK_ACCESS_FS_READ_DIR;
    unsigned long long write_tree = LANDLOCK_ACCESS_FS_WRITE_FILE | LANDLOCK_ACCESS_FS_TRUNCATE |
        LANDLOCK_ACCESS_FS_REMOVE_DIR | LANDLOCK_ACCESS_FS_REMOVE_FILE |
        LANDLOCK_ACCESS_FS_MAKE_DIR | LANDLOCK_ACCESS_FS_MAKE_REG | LANDLOCK_ACCESS_FS_MAKE_SYM |
        LANDLOCK_ACCESS_FS_REFER;
    struct landlock_ruleset_attr attr = {
        .handled_access_fs = read_tree | write_tree | LANDLOCK_ACCESS_FS_MAKE_CHAR |
            LANDLOCK_ACCESS_FS_MAKE_BLOCK | LANDLOCK_ACCESS_FS_MAKE_SOCK | LANDLOCK_ACCESS_FS_MAKE_FIFO,
    };
    int fd = syscall(SYS_landlock_create_ruleset, &attr, sizeof(attr), 0);
    if (fd < 0)
        fail("landlock_create_ruleset");
    allow(fd, "/usr", read_tree);
    allow(fd, "/etc/ld.so.cache", LANDLOCK_ACCESS_FS_READ_FILE);
    allow(fd, "/dev/null", LANDLOCK_ACCESS_FS_READ_FILE | LANDLOCK_ACCESS_FS_WRITE_FILE);
    allow(fd, "/dev/urandom", LANDLOCK_ACCESS_FS_READ_FILE);
    allow(fd, "/probe/work", read_tree | write_tree);
    if (strcmp(argv[1], "provider") == 0)
        allow(fd, "/probe/home/provider.json", LANDLOCK_ACCESS_FS_READ_FILE);
    if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) < 0)
        fail("no_new_privs");
    if (syscall(SYS_landlock_restrict_self, fd, 0) < 0)
        fail("landlock_restrict_self");
    close(fd);
    execv(argv[2], &argv[2]);
    fail("execv");
}
