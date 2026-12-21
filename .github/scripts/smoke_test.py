"""python3 -m unittest discover -s .github/scripts -p "*_test.py" """

import json
import unittest

from smoke import ACCESS, BAD, OPEN, admin_api_problem, gate, health_problem, index_problem

SHA = "dea710ec15f57bdda1c8386ce2e231f4b24b4ab9"


class Gate(unittest.TestCase):
    def test_a_served_page_is_open(self):
        self.assertEqual(gate(200, None), OPEN)

    def test_a_redirect_to_access_is_access(self):
        self.assertEqual(gate(302, "https://myteam.cloudflareaccess.com/cdn-cgi/access/login/x?kid=1"), ACCESS)

    def test_a_redirect_anywhere_else_is_bad(self):
        # A look-alike host must not pass for Access.
        self.assertEqual(gate(302, "https://cloudflareaccess.com.evil.example/login"), BAD)
        self.assertEqual(gate(302, "https://example.com/"), BAD)
        self.assertEqual(gate(302, None), BAD)

    def test_an_error_is_bad(self):
        for status in (404, 500, 502, 503):
            self.assertEqual(gate(status, None), BAD)


class Health(unittest.TestCase):
    def body(self, **kw):
        return json.dumps({"status": "ok", "database": "ok", "version": SHA, **kw})

    def test_this_commit_healthy(self):
        self.assertIsNone(health_problem(200, self.body(), SHA))

    def test_another_commit_is_a_problem(self):
        # What a Worker pointed at the other environment's API looks like.
        self.assertIn("another API", health_problem(200, self.body(version="0" * 40), SHA))

    def test_database_down(self):
        self.assertIn("database", health_problem(200, self.body(database="unreachable"), SHA))

    def test_not_json_or_not_200(self):
        self.assertIsNotNone(health_problem(200, "<html>", SHA))
        self.assertIsNotNone(health_problem(502, self.body(), SHA))


class Index(unittest.TestCase):
    def test_empty_list_is_fine(self):
        self.assertIsNone(index_problem(200, '{"demos": []}'))

    def test_wrong_shapes(self):
        self.assertIsNotNone(index_problem(200, "[]"))
        self.assertIsNotNone(index_problem(200, '{"demos": {}}'))
        self.assertIsNotNone(index_problem(200, "<html>"))
        self.assertIsNotNone(index_problem(503, '{"demos": []}'))


class AdminAPI(unittest.TestCase):
    def test_refused_is_fine(self):
        for status in (401, 403, 503):
            self.assertIsNone(admin_api_problem(status))

    def test_success_is_the_alarm(self):
        self.assertIn("OPEN", admin_api_problem(200))

    def test_anything_else_is_a_problem(self):
        self.assertIsNotNone(admin_api_problem(404))
        self.assertIsNotNone(admin_api_problem(500))


if __name__ == "__main__":
    unittest.main()
