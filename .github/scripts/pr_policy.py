import json
import os
import re
import subprocess
import sys
from dataclasses import dataclass
from pathlib import Path, PurePosixPath
from urllib.request import Request, urlopen

PRODUCTION_LINE_LIMIT = 5000
WAIVER_LABEL = "pr-size-exception"
REQUIRED_SECTIONS = ("Why", "What changed", "Verification")
TITLE = re.compile(r"[a-z][a-z0-9-]*\([a-z0-9][a-z0-9,._/-]*\): \S[^\r\n]*")
COMMIT_SHA = re.compile(r"[0-9a-f]{40}")
WEB_TEST = re.compile(r"\.(test|spec)\.[cm]?[jt]sx?$")
SECTION = re.compile(r"^##[ \t]+(.+?)[ \t]*$", re.MULTILINE)
WAIVER_REASON = re.compile(r"^(?:[-*][ \t]+)?Size waiver:[ \t]*\S.*$", re.MULTILINE)
LOCK_FILES = {"go.sum", "web/package-lock.json"}
TEST_DIRECTORIES = {"test", "tests", "testdata", "e2e", "__tests__"}
MERGE_SETTINGS_QUERY = """
query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    squashMergeAllowed
    mergeCommitAllowed
    rebaseMergeAllowed
  }
}
"""


class PolicyError(Exception):
    pass


@dataclass
class DiffSize:
    production: int = 0
    tests: int = 0
    other: int = 0
    deletions: int = 0
    binary_files: int = 0

    def add(self, path, additions, deletions):
        self.deletions += deletions
        name = PurePosixPath(path)
        if (
            any(part in TEST_DIRECTORIES for part in name.parts[:-1])
            or name.name.endswith("_test.go")
            or (path.startswith("web/") and WEB_TEST.search(name.name))
            or (name.name.startswith("test_") and name.suffix == ".py")
        ):
            self.tests += additions
        elif path in LOCK_FILES or name.suffix.lower() in {".md", ".markdown"}:
            self.other += additions
        else:
            self.production += additions


def github_json(request):
    request.add_unredirected_header("Authorization", f"Bearer {os.environ['GH_TOKEN']}")
    try:
        with urlopen(request, timeout=15) as response:
            return json.load(response)
    except (ValueError, OSError):
        raise PolicyError("Could not read GitHub pull request or repository metadata.") from None


def github_pull_request(repository, number):
    api_url = os.environ["GITHUB_API_URL"].rstrip("/")
    request = Request(f"{api_url}/repos/{repository}/pulls/{number}", headers={
        "Accept": "application/vnd.github+json",
        "X-GitHub-Api-Version": "2022-11-28",
    })
    return github_json(request)


def github_merge_settings(repository):
    owner, name = repository.split("/")
    body = {"query": MERGE_SETTINGS_QUERY, "variables": {"owner": owner, "name": name}}
    request = Request(os.environ["GITHUB_GRAPHQL_URL"], data=json.dumps(body).encode(),
                      headers={"Content-Type": "application/json"})
    response = github_json(request)
    if response.get("errors"):
        raise PolicyError("Could not verify GitHub repository merge settings.")
    return response["data"]["repository"]


def pull_request_refs(pr):
    base, head = pr["base"]["sha"], pr["head"]["sha"]
    if not COMMIT_SHA.fullmatch(base) or not COMMIT_SHA.fullmatch(head):
        raise PolicyError("GitHub did not return valid base and head commit IDs.")
    return pr["base"]["ref"], base, head


def measure_diff(base, head):
    result = subprocess.run(
        ["git", "diff", "--numstat", "-z", "--find-renames",
         "--no-ext-diff", "--no-textconv", f"{base}...{head}", "--"],
        capture_output=True,
        check=True,
    )

    size = DiffSize()
    if not result.stdout:
        return size
    records = iter(result.stdout.removesuffix(b"\0").split(b"\0"))
    for record in records:
        additions, deletions, path = record.split(b"\t", 2)
        if not path:
            next(records)
            path = next(records)
        if additions == b"-" and deletions == b"-":
            size.binary_files += 1
        else:
            size.add(os.fsdecode(path), int(additions), int(deletions))
    return size


def policy_errors(pr, repository, size):
    errors = []
    if not TITLE.fullmatch(pr["title"]):
        errors.append("Use a PR title in the form type(scope): subject.")

    body = "\n".join((pr["body"] or "").splitlines())
    body = re.sub(r"<!--.*?-->", "", body, flags=re.DOTALL)
    section_parts = SECTION.split(body)
    sections = dict(zip(section_parts[1::2], section_parts[2::2]))
    for heading in REQUIRED_SECTIONS:
        if not sections.get(heading, "").strip():
            errors.append(f"Add a nonempty ## {heading} section to the PR body.")

    if size.production > PRODUCTION_LINE_LIMIT:
        if not any(label["name"] == WAIVER_LABEL for label in pr["labels"]):
            errors.append(f"Over {PRODUCTION_LINE_LIMIT} production additions. Split the PR or apply {WAIVER_LABEL}.")
        elif not WAIVER_REASON.search(sections.get("Scope", "")):
            errors.append(f"With {WAIVER_LABEL}, add a nonempty Size waiver: reason under ## Scope.")

    if (
        repository["squashMergeAllowed"] is not True
        or repository["mergeCommitAllowed"] is not False
        or repository["rebaseMergeAllowed"] is not False
    ):
        errors.append("GitHub repository settings must allow squash merges only.")
    return errors


def main():
    try:
        event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_bytes())
        number = event["number"]
        if type(number) is not int or number < 1:
            raise PolicyError("GitHub did not return a valid pull request number.")

        repository = os.environ["GITHUB_REPOSITORY"]
        pr = github_pull_request(repository, number)
        pr_refs = pull_request_refs(pr)
        if pull_request_refs(event["pull_request"]) != pr_refs:
            raise PolicyError("The pull request base or head moved. Run CI on the current pull request.")
        merge_settings = github_merge_settings(repository)
        _, base, head = pr_refs
        size = measure_diff(base, head)
        print(
            f"Production additions: {size.production}\n"
            f"Test additions: {size.tests}\n"
            f"Other additions: {size.other}\n"
            f"Deletions: {size.deletions}\n"
            f"Binary files: {size.binary_files}"
        )
        errors = policy_errors(pr, merge_settings, size)
    except PolicyError as error:
        print(str(error), file=sys.stderr)
        return 1
    except subprocess.CalledProcessError:
        print("Could not measure the pull request diff at the required commits.", file=sys.stderr)
        return 1
    except (KeyError, OSError, StopIteration, TypeError, ValueError):
        print("Could not validate the pull request inputs.", file=sys.stderr)
        return 1

    for error in errors:
        print(error, file=sys.stderr)
    return int(bool(errors))


if __name__ == "__main__":
    sys.exit(main())
