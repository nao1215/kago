"""Tests for check-site.py: it accepts a site showing every source entry and
names each entry a page leaves out.

    python3 -m unittest discover -s website/tools -p 'test_*.py'
"""

import importlib.util
import json
import os
import tempfile
import unittest

_spec = importlib.util.spec_from_file_location(
    "check_site", os.path.join(os.path.dirname(os.path.abspath(__file__)), "check-site.py"))
check_site = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(check_site)

VOCABULARY = (
    "app | Scenario, Spec | App | required:  | choice:  | Launch configuration.\n"
    "command | App | string | required:  | choice:  | Program to launch.\n"
)
ALIGNMENT = "# kago key | kago meaning | atago v0.0.0 counterpart\ncommand | Program. | atago service: Program.\n"
DIAGNOSTICS = [{"code": "KGO2001", "exit_code": 2, "summary": "Invalid YAML", "detail": "d", "fix": "Correct it."}]
SINCE = {"keys": {"Spec.app": "v0.1.0", "Scenario.app": "v0.2.0", "App.command": "unreleased"},
         "diagnostics": {"KGO2001": "v0.1.0"}}
SPEC = "version: '1'\nscenarios:\n- name: first\n  steps:\n  - shot: initial\n- name: second\n  steps: []\n"

PAGES = {
    "reference": '<h2 id=spec>Spec</h2><table><tr><td><code>app</code></td><td>App</td><td>v0.1.0</td></tr></table>'
                 '<h2 id=scenario>Scenario</h2><table><tr><td><code>app</code></td><td>App</td><td>v0.2.0</td></tr></table>'
                 '<h2 id=app>App</h2><table><tr><td><code>command</code></td><td>string</td><td>unreleased</td></tr></table>',
    "diagnostics": '<table><tr><td><a href="#kgo2001">KGO2001</a></td><td>2</td><td>Invalid YAML</td><td>v0.1.0</td></tr></table>'
                   '<h2 id=kgo2001>KGO2001</h2>Invalid YAML Correct it.',
    "atago": '<td><code>command</code></td>',
    "applications": 'e2e/thirdparty/demo.kago.yaml <code>first</code> <code>second</code>',
}


class CheckSiteTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = self.tmp.name
        self.public = os.path.join(self.root, "public")
        self.write("schema/vocabulary.txt", VOCABULARY)
        self.write("schema/atago-alignment.txt", ALIGNMENT)
        self.write("schema/diagnostics.json", json.dumps(DIAGNOSTICS))
        self.write("schema/since.json", json.dumps(SINCE))
        self.write("e2e/thirdparty/demo.kago.yaml", SPEC)
        for page, body in PAGES.items():
            self.write(f"public/{page}/index.html", body)

    def tearDown(self):
        self.tmp.cleanup()

    def write(self, rel, text):
        path = os.path.join(self.root, rel)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as f:
            f.write(text)

    def errors(self):
        out = []
        for check in (check_site.check_reference, check_site.check_diagnostics,
                      check_site.check_atago, check_site.check_applications):
            out.extend(check(self.root, self.public))
        return out

    def test_complete_site_passes(self):
        self.assertEqual(self.errors(), [])

    def test_each_missing_entry_is_named(self):
        cases = {
            "reference": ("<h2 id=app>App</h2><table><tr><td><code>command</code>", "<h2 id=app>App</h2><table><tr><td>", "key command missing under App"),
            "diagnostics": ("Correct it.", "", "KGO2001 fix missing"),
            "atago": ("<td><code>command</code></td>", "", "key command missing"),
            "applications": ("e2e/thirdparty/demo.kago.yaml", "", "spec thirdparty/demo.kago.yaml missing"),
        }
        for page, (old, new, want) in cases.items():
            with self.subTest(page=page):
                self.write(f"public/{page}/index.html", PAGES[page].replace(old, new))
                self.assertTrue(any(want in e for e in self.errors()), self.errors())
                self.write(f"public/{page}/index.html", PAGES[page])

    def test_each_missing_release_is_named(self):
        cases = {
            "reference": ("<td>v0.2.0</td>", "<td></td>", "key app under Scenario does not show since v0.2.0"),
            "diagnostics": ("<td>v0.1.0</td>", "<td>v0.0.1</td>", "KGO2001 does not show since v0.1.0"),
        }
        for page, (old, new, want) in cases.items():
            with self.subTest(page=page):
                self.write(f"public/{page}/index.html", PAGES[page].replace(old, new))
                self.assertTrue(any(want in e for e in self.errors()), self.errors())
                self.write(f"public/{page}/index.html", PAGES[page])

    def test_scenario_names_ignore_nested_names(self):
        self.write("e2e/thirdparty/demo.kago.yaml", SPEC + "  - name: nested\n")
        names = check_site.scenario_names(os.path.join(self.root, "e2e/thirdparty/demo.kago.yaml"))
        self.assertEqual(names, ["first", "second"])


if __name__ == "__main__":
    unittest.main()
