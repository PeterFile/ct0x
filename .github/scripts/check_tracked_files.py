import subprocess
import sys


if __name__ == "__main__":
    root = subprocess.check_output(["git", "rev-parse", "--show-toplevel"]).removesuffix(b"\n")
    ignored = subprocess.check_output(["git", "ls-files", "-ci", "-z", "--exclude-from=.gitignore"], cwd=root)
    if ignored:
        sys.exit("The Git index contains files excluded by the root .gitignore. "
                 "At the repository root, run git ls-files -ci --exclude-from=.gitignore.")
