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
    "app | Scenario, Spec | App | required:  | choice:  | qualifies:  | Launch configuration.\n"
    "command | App | string | required:  | choice:  | qualifies:  | Program to launch.\n"
)
ALIGNMENT = "# kago key | kago meaning | atago v0.0.0 counterpart\ncommand | Program. | atago service: Program.\n"
DIAGNOSTICS = [{"code": "KGO2001", "exit_code": 2, "summary": "Invalid YAML", "detail": "d", "fix": "Correct it."}]
SPEC = "version: '1'\nscenarios:\n- name: first\n  steps:\n  - shot: initial\n- name: second\n  steps: []\n"

PAGES = {
    "reference": '<h2 id=spec>Spec</h2><code>app</code><table></table>'
                 '<h2 id=scenario>Scenario</h2><code>app</code>'
                 '<h2 id=app>App</h2><code>command</code>',
    "diagnostics": '<h2 id=kgo2001>KGO2001</h2>Invalid YAML Correct it.',
    "atago": '<td><code>command</code></td>',
    "applications": 'e2e/thirdparty/demo.kago.yaml <code>first</code> <code>second</code> '
                    'e2e/rosier/flow.kago.yaml <code>first</code> <code>second</code>',
}


class CheckSiteTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = self.tmp.name
        self.public = os.path.join(self.root, "public")
        self.write("schema/vocabulary.txt", VOCABULARY)
        self.write("schema/atago-alignment.txt", ALIGNMENT)
        self.write("schema/diagnostics.json", json.dumps(DIAGNOSTICS))
        self.write("e2e/thirdparty/demo.kago.yaml", SPEC)
        self.write("e2e/rosier/flow.kago.yaml", SPEC)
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
            "reference": ("<h2 id=app>App</h2><code>command</code>", "<h2 id=app>App</h2>", "key command missing under App"),
            "diagnostics": ("Correct it.", "", "KGO2001 fix missing"),
            "atago": ("<td><code>command</code></td>", "", "key command missing"),
            "applications": ("e2e/rosier/flow.kago.yaml", "", "spec rosier/flow.kago.yaml missing"),
        }
        for page, (old, new, want) in cases.items():
            with self.subTest(page=page):
                self.write(f"public/{page}/index.html", PAGES[page].replace(old, new))
                self.assertTrue(any(want in e for e in self.errors()), self.errors())
                self.write(f"public/{page}/index.html", PAGES[page])

    def test_scenario_names_ignore_nested_names(self):
        self.write("e2e/rosier/flow.kago.yaml", SPEC + "  - name: nested\n")
        names = check_site.scenario_names(os.path.join(self.root, "e2e/rosier/flow.kago.yaml"))
        self.assertEqual(names, ["first", "second"])


if __name__ == "__main__":
    unittest.main()
