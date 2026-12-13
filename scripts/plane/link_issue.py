import html
import http.client
import json
import os
import subprocess
from pathlib import Path
from urllib.parse import urlencode
from uuid import UUID

REPO = "ScalaStudios/Halo"
PROJECT = "009c0cc7-6eb6-487d-8cc2-a5602c34ae2e"
HOST = "plane.scala.gg"
ITEMS = f"/api/v1/workspaces/scala-suite/projects/{PROJECT}/work-items/"


def plane(path, payload=None):
    key = os.environ.get("PLANE_API_KEY")
    if not key:
        raise RuntimeError("Configure the PLANE_API_KEY repository secret")
    connection = http.client.HTTPSConnection(HOST, timeout=30)
    try:
        connection.request(
            "GET" if payload is None else "POST",
            path,
            body=json.dumps(payload) if payload is not None else None,
            headers={"X-API-Key": key, "Content-Type": "application/json"},
        )
        response = connection.getresponse()
        if payload is None and response.status == 404:
            return None
        if response.status not in (200, 201):
            raise RuntimeError(f"Plane returned HTTP {response.status}")
        return json.load(response)
    finally:
        connection.close()


def work_item(issue):
    number = int(issue["number"])
    source = {"external_source": "github", "external_id": f"{REPO}#{number}"}
    item = plane(ITEMS + "?" + urlencode(source))
    if item is None:
        url = f"https://github.com/{REPO}/issues/{number}"
        author = html.escape(issue["user"]["login"])
        body = html.escape(issue["body"] or "").replace("\n", "<br>")
        item = plane(ITEMS, {
            **source,
            "name": issue["title"],
            "description_html": (
                f'<p><a href="{url}">GitHub #{number}</a> · '
                f'Opened by @{author} on {issue["created_at"]}</p><p>{body}</p>'
            ),
        })
    if item["project"] != PROJECT or any(item[k] != v for k, v in source.items()):
        raise RuntimeError("Plane returned an unrelated work item")
    return f'[HALO-{int(item["sequence_id"])}](https://{HOST}/scala-suite/projects/{PROJECT}/issues/{UUID(item["id"])})'


def link(issue):
    message = "Tracked in Plane as " + work_item(issue) + "."
    path = f'repos/{REPO}/issues/{int(issue["number"])}/comments'
    gh = ["gh", "api", path]
    env = {k: v for k, v in os.environ.items() if k != "PLANE_API_KEY"}
    replies = subprocess.check_output(
        [*gh, "--paginate", "--jq", '.[] | select(.user.login == "github-actions[bot]") | .body'],
        text=True, env=env,
    )
    if message not in replies.splitlines():
        subprocess.run([*gh, "--silent", "-f", "body=" + message], check=True, env=env)


if __name__ == "__main__":
    link(json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text())["issue"])
