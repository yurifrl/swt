"""Create Kubernetes/swt in 1Password, or check an existing item without editing it."""
import json
import os
import subprocess
import sys


def item(command, *args, data=None):
    # Do not pass secrets as arguments or print the CLI's raw output.
    try:
        result = subprocess.run(
            ["op", "item", command, *args, "--account=my.1password.com", "--format=json"],
            input=json.dumps(data) if data else "",
            text=True,
            capture_output=True,
            timeout=100,
            check=True,
        )
        return json.loads(result.stdout)
    except (OSError, ValueError, subprocess.SubprocessError):
        raise RuntimeError(
            f"1Password item {command} failed. Check the CLI, desktop unlock and vault access."
        ) from None


def fields(record):
    return {field.get("label"): field for field in record.get("fields", [])}


def provision():
    key = os.environ.get("PERSONAL_OPENROUTER_API_KEY") or os.getenv("OPENROUTER_API_KEY")
    if not key or not key.startswith("sk-or-"):
        raise RuntimeError("Set PERSONAL_OPENROUTER_API_KEY or OPENROUTER_API_KEY.")
    login = fields(item("get", "swt", "--vault=Private"))
    desired = {
        "SWT_SOUNDCORE_EMAIL": login.get("email", {}).get("value"),
        "SWT_SOUNDCORE_PASSWORD": login.get("password", {}).get("value"),
        "OPENROUTER_API_KEY": key,
    }
    if not all(desired.values()):
        raise RuntimeError("Missing email or password on Private/swt.")
    matches = [
        entry for entry in item("list", "--vault=Kubernetes")
        if entry["title"].casefold() == "swt"
    ]
    if len(matches) > 1:
        raise RuntimeError("Multiple Kubernetes/swt items. Resolve the duplicate titles.")
    if not matches:
        item("create", "-", "--vault=Kubernetes", data={
            "title": "swt",
            "category": "SECURE_NOTE",
            "fields": [
                {"label": label, "type": "CONCEALED", "value": value}
                for label, value in desired.items()
            ],
        })
    actual = fields(item("get", "swt", "--vault=Kubernetes"))
    for label, value in desired.items():
        field = actual.get(label, {})
        if field.get("value") != value or field.get("type") != "CONCEALED":
            raise RuntimeError(f"Check {label} in Kubernetes/swt. Existing fields left unchanged.")
    print("Verified the concealed Soundcore login and OpenRouter key in Kubernetes/swt.")


if __name__ == "__main__":
    try:
        provision()
    except RuntimeError as exc:
        sys.exit(str(exc))
