import unittest
from unittest.mock import patch

import link_issue

ISSUE = {
    "number": 165,
    "title": "Example",
    "user": {"login": "reporter"},
    "created_at": "2026-12-01T00:00:00Z",
    "body": "<b>example</b>\nsecond line",
}
ITEM = {
    "external_source": "github",
    "external_id": "ScalaStudios/Halo#165",
    "sequence_id": 83,
    "project": link_issue.PROJECT,
    "id": "f8a1ded5-dd53-4af6-9f3e-a1ee32ec0533",
}


class LinkIssueTest(unittest.TestCase):
    @patch("link_issue.subprocess.run")
    @patch("link_issue.subprocess.check_output")
    @patch("link_issue.plane", side_effect=[None, ITEM, ITEM])
    def test_create_and_reopen(self, plane, comments, post):
        comments.return_value = ""
        link_issue.link(ISSUE)
        payload = plane.call_args.args[1]
        self.assertEqual(payload["external_id"], ITEM["external_id"])
        self.assertIn("https://github.com/ScalaStudios/Halo/issues/165", payload["description_html"])
        self.assertIn("&lt;b&gt;example&lt;/b&gt;<br>second line", payload["description_html"])
        message = post.call_args.args[0][-1].removeprefix("body=")
        self.assertIn("[HALO-83]", message)
        self.assertIn(ITEM["id"], message)
        comments.return_value = message + "\n"
        link_issue.link(ISSUE)
        post.assert_called_once()
        self.assertEqual(plane.call_count, 3)
        self.assertEqual(plane.call_args_list[0], plane.call_args_list[2])

    @patch("link_issue.plane", return_value={**ITEM, "external_id": "another issue"})
    def test_reject_wrong_match(self, plane):
        with self.assertRaises(RuntimeError):
            link_issue.work_item(ISSUE)
        plane.assert_called_once()

    @patch("link_issue.http.client.HTTPSConnection")
    def test_failed_lookup_does_not_create(self, connection):
        connection.return_value.getresponse.return_value.status = 429
        with patch.dict("os.environ", {"PLANE_API_KEY": "test"}):
            with self.assertRaisesRegex(RuntimeError, "429"):
                link_issue.work_item(ISSUE)
        connection.return_value.request.assert_called_once()
