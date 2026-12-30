#!/usr/bin/env python3
"""docs/how-it-works.md's pictures are what scripts/gen-how-diagrams.py draws.

* CURRENT: docs/img/how/ holds exactly the script's files, byte for byte. The
  colours and icons come from the app's own (web/css/tokens.css,
  web/badge-src/), so a change there makes them stale too.
* EMBEDDED: the guide shows every picture, and the README the overview, in both
  themes, with the picture's own description as its alt text.
* READABLE: every text colour is at least 4.5:1 on what it is written on.

Standard library only, no network.
"""
import html
import importlib.util
import pathlib
import re
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
spec = importlib.util.spec_from_file_location("gen_how_diagrams", ROOT / "scripts/gen-how-diagrams.py")
gen = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gen)

STALE = "run python3 scripts/gen-how-diagrams.py and commit docs/img/how/"


def contrast(a, b):
    def lum(c):
        v = [int(c[i:i + 2], 16) / 255 for i in (1, 3, 5)]
        v = [x / 12.92 if x <= 0.04045 else ((x + 0.055) / 1.055) ** 2.4 for x in v]
        return 0.2126 * v[0] + 0.7152 * v[1] + 0.0722 * v[2]
    hi, lo = sorted((lum(a), lum(b)), reverse=True)
    return (hi + 0.05) / (lo + 0.05)


def embeds(text, base):
    """{picture: alt} of every themed <picture> of docs/img/how in text."""
    want = (r'<source media="\(prefers-color-scheme: dark\)" srcset="{b}([\w-]+)-dark\.svg">\s*'
            r'<source media="\(prefers-color-scheme: light\)" srcset="{b}\1-light\.svg">\s*'
            r'<img src="{b}\1-light\.svg" width="\d+" alt="([^"]*)">').replace("{b}", re.escape(base))
    return {m[1]: html.unescape(m[2]) for m in re.finditer(want, text)}


class HowDiagrams(unittest.TestCase):
    def test_committed_files_are_what_the_script_draws(self):
        want = {name: svg for name, (svg, _) in gen.render().items()}
        self.assertEqual(len(want), 12)
        have = {p.name: p.read_text() for p in gen.OUT.iterdir()}
        self.assertEqual(sorted(have), sorted(want), STALE)
        for name, svg in want.items():
            self.assertTrue(have[name] == svg, f"docs/img/how/{name} is stale: {STALE}")

    def test_every_picture_is_shown_in_both_themes_with_its_description(self):
        descs = {name: p[3] for name, p in gen.PICTURES.items()}
        self.assertEqual(embeds((ROOT / "docs/how-it-works.md").read_text(), "img/how/"), descs)
        self.assertEqual(embeds((ROOT / "README.md").read_text(), "docs/img/how/"), {"overview": descs["overview"]})

    def test_text_contrast(self):
        self.assertLess(contrast("#777777", "#FFFFFF"), 4.5, "control")
        for name, (_, pairs) in gen.render().items():
            self.assertGreater(len(pairs), 2, name)
            for ink, ground in pairs:
                self.assertGreaterEqual(contrast(ink, ground), 4.5, f"{name}: {ink} on {ground}")


if __name__ == "__main__":
    unittest.main(verbosity=2)
