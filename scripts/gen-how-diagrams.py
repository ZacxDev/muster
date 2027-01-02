#!/usr/bin/env python3
"""Draw the pictures of docs/how-it-works.md: docs/img/how/<name>-<theme>.svg.

    python3 scripts/gen-how-diagrams.py          # write them
    python3 tests/how_diagrams_test.py           # CI's check: committed == drawn

Each picture is drawn once, below, and written in a dark and a light version.
The colours are read from web/css/tokens.css and the icons from
web/badge-src/, so neither is copied here. Standard library only.

RULES THE DRAWINGS KEEP
* 400 units wide, no text under 14: on a phone that shows them 330 px wide the
  smallest word is still more than 11 px.
* The same thing always has the same icon, colour and tile: a round tile for
  someone who acts (you, the chief, a session, an officer), a square one for a
  thing (a task, a page, an ask). Every box also has its name in words.
* An <img> loads no font, so the text is the reader's own system font. text()
  refuses a line that would not fit in a wide one (WIDE_EM).
* The alt text in the documents is DESC here, held equal by the test.
"""
import pathlib
import re
import sys
from xml.sax.saxutils import escape

ROOT = pathlib.Path(__file__).resolve().parent.parent
OUT = ROOT / "docs/img/how"
THEMES = ("dark", "light")
W = 400
FONT = "system-ui, -apple-system, 'Segoe UI', Roboto, 'Helvetica Neue', Arial, sans-serif"
MIN_SIZE = 14
# The average width of a character, in em, in a wide fallback font (DejaVu
# Sans, Verdana), regular and bold.
WIDE_EM = {400: 0.60, 700: 0.67}

# What a thing is drawn with: its icon, its colour (a --mu-<c>-fg / -bg pair,
# or the accent) and whether it acts.
KINDS = {
    "you": ("you", "accent", True),
    "chief": ("chief", "st-review", True),
    "session": ("session", "st-progress", True),
    "officer": ("officer", "st-running", True),
    "task": ("task", "st-complete", False),
    "page": ("page", "st-open", False),
    "ask": ("ask", "st-warning", False),
}
# The one icon the app has no badge for, on the badges' 96-unit grid.
YOU_ICON = ('<rect fill="none" stroke="#FFFFFF" stroke-width="8" x="26" y="8" width="44" height="80" rx="11"/>'
            '<path fill="none" stroke="#FFFFFF" stroke-width="8" stroke-linecap="round" d="M43 72 H53"/>')


def tokens(theme):
    """The palette's colours for theme, as #RRGGBB, read from tokens.css."""
    css = (ROOT / "web/css/tokens.css").read_text()
    dark, light = css.split(":root:not(.dark) {")
    block = dark if theme == "dark" else light
    return {m[1]: "#%02X%02X%02X" % tuple(map(int, m[2].split()))
            for m in re.finditer(r"--mu-([\w-]+): (\d+ \d+ \d+);", block)}


def icon(name):
    if name == "you":
        return YOU_ICON
    svg = (ROOT / f"web/badge-src/{name}.svg").read_text()
    return re.search(r"</title>\s*(.*?)\s*</svg>", svg, re.S)[1]


class Drawing:
    def __init__(self, theme, height):
        self.c, self.h, self.out = tokens(theme), height, []
        # Every (text, ground) pair used, for the test's contrast check.
        self.pairs = set()

    def ink(self, kind):
        """A kind's colour and the ground of its tile."""
        c = KINDS[kind][1]
        return (self.c["accent"], self.c["s3"]) if c == "accent" else (self.c[c + "-fg"], self.c[c + "-bg"])

    def rect(self, x, y, w, h, fill, stroke, rx=14, extra=""):
        self.out.append(f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="{rx}" fill="{fill}" stroke="{stroke}" stroke-width="1.5"{extra}/>')

    def text(self, x, y, s, room, size=14, weight=400, color="text2", anchor="start", ground="s1"):
        if size < MIN_SIZE:
            raise ValueError(f"{s!r}: {size} is under {MIN_SIZE}")
        if len(s) * size * WIDE_EM[weight] > room:
            raise ValueError(f"{s!r} needs {len(s) * size * WIDE_EM[weight]:.0f} in a wide font, and has {room}")
        fill, on = self.c[color], self.c[ground]
        self.pairs.add((fill, on))
        self.out.append(f'<text x="{x}" y="{y}" font-size="{size}" font-weight="{weight}" fill="{fill}" text-anchor="{anchor}">{escape(s)}</text>')

    def tile(self, kind, cx, cy, size=36):
        name, _, acts = KINDS[kind]
        fg, bg = self.ink(kind)
        self.rect(cx - size / 2, cy - size / 2, size, size, bg, fg, rx=size / 2 if acts else 8)
        k = size * 0.58 / 96
        self.out.append(f'<g transform="translate({cx - 48 * k:.2f} {cy - 48 * k:.2f}) scale({k:.4f})">{icon(name).replace("#FFFFFF", fg)}</g>')

    def card(self, kind, x, y, w, h, title, lines, step=None):
        """A box: its tile on the left, its name and lines beside it."""
        self.rect(x, y, w, h, self.c["s1"], self.ink(kind)[0])
        self.tile(kind, x + 32, y + h / 2)
        tx, room = x + 62, w - 62 - (38 if step else 8)
        top = y + h / 2 - (len(lines) * 19) / 2 + 5
        self.text(tx, top, title, room, 16, 700, "text")
        for i, s in enumerate(lines):
            self.text(tx, top + 20 + 19 * i, s, room)
        if step:
            self.step(x + w - 22, y + h / 2, step)

    def stack(self, kind, x, y, w, h, title, lines):
        """A narrow box: its tile on top, its name and lines under it."""
        self.rect(x, y, w, h, self.c["s1"], self.ink(kind)[0])
        self.tile(kind, x + w / 2, y + 30)
        self.text(x + w / 2, y + 68, title, w - 8, 16, 700, "text", "middle")
        for i, s in enumerate(lines):
            self.text(x + w / 2, y + 88 + 18 * i, s, w - 6, anchor="middle")

    def step(self, cx, cy, n):
        self.out.append(f'<circle cx="{cx}" cy="{cy}" r="12" fill="{self.c["accent"]}"/>')
        self.text(cx, cy + 5, str(n), 24, 14, 700, "on-accent", "middle", "accent")

    def chip(self, x, y, w, s, h=34):
        """A small label: what a box holds."""
        self.rect(x, y, w, h, self.c["s2"], self.c["edge"], rx=9)
        self.text(x + w / 2, y + h / 2 + 5, s, w - 8, color="text", anchor="middle", ground="s2")

    def arrow(self, *pts, both=False):
        """A line through pts with a head at its end (and its start)."""
        col = self.c["text2"]

        def head(tip, back):
            (x, y), (bx, by) = tip, back
            dx, dy = (x > bx) - (x < bx), (y > by) - (y < by)
            a, b = (x - 10 * dx - 6 * dy, y - 10 * dy - 6 * dx), (x - 10 * dx + 6 * dy, y - 10 * dy + 6 * dx)
            self.out.append(f'<path d="M{x} {y} L{a[0]} {a[1]} L{b[0]} {b[1]} Z" fill="{col}"/>')
            return x - 8 * dx, y - 8 * dy

        line = list(pts)
        line[-1] = head(pts[-1], pts[-2])
        if both:
            line[0] = head(pts[0], pts[1])
        d = "M" + " L".join(f"{x} {y}" for x, y in line)
        self.out.append(f'<path d="{d}" fill="none" stroke="{col}" stroke-width="2.5" stroke-linejoin="round"/>')

    def svg(self, title, desc):
        body = "\n".join(self.out)
        return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {self.h}" width="{W}" height="{self.h}" '
                f'role="img" aria-labelledby="t d" font-family="{FONT}">\n'
                f'<title id="t">{escape(title)}</title>\n<desc id="d">{escape(desc)}</desc>\n'
                f'<rect x="0.75" y="0.75" width="{W - 1.5}" height="{self.h - 1.5}" rx="18" fill="{self.c["bg"]}" stroke="{self.c["line"]}" stroke-width="1.5"/>\n'
                f"{body}\n</svg>\n")


# ---- the pictures ----------------------------------------------------------

def overview(d):
    d.card("you", 14, 14, 372, 64, "You", ["on your phone or computer"])
    d.stack("chief", 14, 130, 118, 134, "Chief", ["Finds the", "right session", "for the work"])
    d.stack("ask", 141, 130, 118, 134, "Asks", ["Questions", "waiting for", "your answer"])
    d.stack("page", 268, 130, 118, 134, "Pages", ["Results to", "look at", "and share"])
    d.arrow((73, 78), (73, 130), both=True)
    d.arrow((200, 78), (200, 130), both=True)
    d.arrow((327, 130), (327, 78))
    # The agents, in one frame: what leaves the frame comes from either.
    d.rect(14, 316, 372, 186, d.c["s2"], d.c["edge"])
    d.text(232, 337, "Your agents", 230, 14, 700, "text", "middle", "s2")
    d.stack("session", 24, 350, 172, 142, "Sessions", ["Claude Code, Codex", "and others, on", "your machines"])
    d.stack("officer", 204, 350, 172, 142, "Officers", ["Each has one", "standing job and", "wakes to do it"])
    d.arrow((73, 264), (73, 350))
    d.arrow((200, 264), (200, 316), both=True)
    d.arrow((327, 316), (327, 264))
    d.card("task", 14, 554, 372, 64, "Tasks", ["The shared to-do list"])
    d.arrow((200, 502), (200, 554), both=True)


def asks(d):
    """Two lanes, time running down: the session on the left, you on the right."""
    for kind, x, name in (("session", 14, "Session"), ("you", 222, "You")):
        d.rect(x, 14, 164, 372, d.c["s1"], d.ink(kind)[0])
        d.tile(kind, x + 32, 46)
        d.text(x + 60, 52, name, 98, 16, 700, "text")
    d.step(36, 106, 1)
    d.text(56, 104, "It gets stuck", 118, color="text")
    d.text(56, 123, "and asks you", 118, color="text")
    d.rect(26, 158, 140, 108, d.c["s2"], d.c["edge"], rx=10, extra=' stroke-dasharray="5 5"')
    d.text(96, 217, "It waits for you", 136, anchor="middle", ground="s2")
    d.step(36, 316, 4)
    d.text(56, 314, "It reads your", 118, color="text")
    d.text(56, 333, "answer and", 118, color="text")
    d.text(56, 352, "carries on", 118, color="text")

    d.step(244, 106, 2)
    d.text(264, 104, "The question", 118, color="text")
    d.text(264, 123, "reaches you", 118, color="text")
    d.rect(232, 146, 144, 132, d.c["st-warning-bg"], d.c["st-warning-fg"], rx=10)
    d.tile("ask", 252, 168, 26)
    d.text(272, 173, "Merge now?", 100, 14, 700, "text", ground="st-warning-bg")
    d.chip(242, 192, 124, "Merge it")
    d.chip(242, 234, 124, "Wait for me")
    d.step(244, 316, 3)
    d.text(264, 314, "You tap", 118, color="text")
    d.text(264, 333, "an answer", 118, color="text")

    d.arrow((178, 106), (222, 106))
    d.arrow((222, 316), (178, 316))


def chief(d):
    d.card("you", 14, 14, 180, 64, "You", ["hand it work"])
    d.card("task", 206, 14, 180, 64, "A task", ["arrives"])
    d.arrow((104, 78), (104, 122))
    d.arrow((296, 78), (296, 122))
    d.rect(14, 122, 372, 168, d.c["s1"], d.ink("chief")[0])
    d.tile("chief", 46, 156)
    d.text(76, 152, "Chief", 270, 16, 700, "text")
    d.text(76, 172, "Looks at what each session is on", 304)
    fg, bg = d.ink("session")
    for i, (s, fits) in enumerate((("Sign-in page", False), ("Billing emails", True), ("Release notes", False))):
        y = 188 + 32 * i
        d.rect(28, y, 344, 27, bg if fits else d.c["s2"], fg if fits else d.c["line"], rx=8)
        d.tile("session", 44, y + 13.5, 20)
        d.text(62, y + 18.5, s, 150, 14, 700 if fits else 400, "text", ground="st-progress-bg" if fits else "s2")
        if fits:
            d.text(362, y + 18.5, "\u2713 this one", 100, 14, 700, "st-progress-fg", "end", "st-progress-bg")
    d.arrow((104, 290), (104, 376))
    d.arrow((296, 290), (296, 376))
    d.rect(22, 312, 164, 30, d.c["bg"], d.c["line"], rx=15)
    d.text(104, 332, "One clearly fits", 160, 14, 700, "text", "middle", "bg")
    d.rect(214, 312, 164, 30, d.c["bg"], d.c["line"], rx=15)
    d.text(296, 332, "None, or unsure", 160, 14, 700, "text", "middle", "bg")
    d.card("session", 14, 376, 180, 74, "Session", ["gets the work"])
    d.card("you", 206, 376, 180, 74, "You", ["decide"])


def officers(d):
    d.rect(14, 14, 310, 112, d.c["s1"], d.c["edge"])
    d.text(28, 42, "Something for it to do", 260, 16, 700, "text")
    d.step(302, 37, 1)
    d.chip(24, 62, 92, "A schedule", h=46)
    d.chip(123, 62, 92, "Run now", h=46)
    d.chip(222, 62, 92, "A message", h=46)
    d.arrow((169, 126), (169, 162))
    d.card("officer", 14, 162, 310, 70, "The officer wakes", ["and does the work"], 2)
    d.arrow((169, 232), (169, 268))
    d.card("ask", 14, 268, 310, 88, "It asks you first", ["Nothing is posted or sent", "until you say yes"], 3)
    d.arrow((169, 356), (169, 392))
    d.card("officer", 14, 392, 310, 70, "It goes to sleep", ["until there is more to do"], 4)
    d.arrow((324, 427), (344, 427), (344, 70), (324, 70))
    for i, s in enumerate(("Next", "time")):
        d.text(353, 244 + 19 * i, s, 36, ground="bg")


def tasks(d):
    def moved(y, kind, s):
        d.arrow((46, y), (46, y + 58))
        d.tile(kind, 84, y + 29, 28)
        d.text(106, y + 34, s, 190, ground="bg")

    d.card("task", 14, 14, 282, 66, "Open", ["Written down, not started"])
    moved(80, "session", "An agent picks it up")
    d.card("task", 14, 138, 282, 66, "In progress", ["Someone is on it"])
    moved(204, "session", "The agent has finished")
    d.card("task", 14, 262, 282, 66, "Ready for review", ["You are told, and look"])
    moved(328, "you", "You say it is done")
    d.card("task", 14, 386, 282, 66, "Complete", ["You looked, and you agree"])
    d.arrow((296, 295), (320, 295), (320, 171), (296, 171))
    for i, s in enumerate(("Not", "right", "yet")):
        d.text(331, 219 + 19 * i, s, 56, ground="bg")


def pages(d):
    d.card("session", 14, 14, 372, 66, "An agent makes a page", ["to show or ask something"], 1)
    d.arrow((200, 80), (200, 114))
    d.card("page", 14, 114, 372, 66, "Private at first", ["Only you can open it"], 2)
    d.arrow((200, 180), (200, 214))
    d.rect(14, 214, 372, 172, d.c["s2"], d.c["edge"])
    d.text(28, 243, "It is shared, one of two ways", 320, 16, 700, "text", ground="s2")
    d.step(364, 238, 3)
    d.stack("you", 24, 260, 172, 116, "You", ["share it", "with one tap"])
    d.stack("session", 204, 260, 172, 116, "The agent", ["shares it, and", "you are told"])
    d.arrow((200, 386), (200, 420))
    d.card("page", 14, 420, 372, 66, "Open to others", ["Anyone with the link can look"], 4)
    d.arrow((200, 486), (200, 520))
    d.card("session", 14, 520, 372, 66, "Answers come back", ["to the agent that made it"], 5)


# name: (height, draw, title, DESC). DESC is the whole story in words: the
# picture's <desc>, and its alt text in the documents.
PICTURES = {
    "overview": (632, overview, "How the parts of muster fit together",
                 "You, on your phone or computer, are at the top. Below you are three things. The chief: you talk to it, "
                 "and it finds the right session for the work. Asks: questions waiting for your answer, which goes back to "
                 "the agent that asked. Pages: results from your agents to look at and share. Below those are your agents: "
                 "sessions, which are Claude Code, Codex and others on your machines, and officers, which each have one "
                 "standing job and wake to do it. At the bottom are tasks, the shared to-do list your agents work from and add to."),
    "asks": (400, asks, "An agent asks, you answer, it carries on",
             "Two columns, a session and you. 1: the session gets stuck and asks you. 2: the question reaches you, here "
             "“Merge now?” with the buttons “Merge it” and “Wait for me”. Meanwhile the session "
             "waits for you. 3: you tap an answer. 4: the same session reads your answer and carries on."),
    "chief": (464, chief, "The chief finds the right session",
              "You hand the chief work, or a task arrives. Either way the chief looks at what each session is on, here the sign-in "
              "page, billing emails and release notes. When one clearly fits, that session gets the work. When none does, or "
              "the chief is unsure, you decide."),
    "officers": (476, officers, "An officer wakes, works, asks you and sleeps",
                 "A loop of four steps. 1: there is something for the officer to do, because of a schedule, because you "
                 "pressed Run now, or because a message arrived. 2: the officer wakes and does the work. 3: it asks you first; "
                 "nothing is posted or sent until you say yes. 4: it goes to sleep until there is more to do, and "
                 "next time it starts again at 1."),
    "tasks": (466, tasks, "A task from open to complete",
              "A task moves through four stages. Open: written down, not started. An agent picks it up and it is in progress: "
              "someone is on it. The agent has finished and it is ready for review: you are told, and look. You say it is done "
              "and it is complete: you looked, and you agree. If the work is not right yet, it goes from ready for review back to "
              "in progress."),
    "pages": (600, pages, "A page from private to shared, and the answers back",
              "1: an agent makes a page, to show or ask something. 2: the page is private at first, and only you can open it. "
              "3: it is shared, one of two ways: you share it with one tap, or the agent shares it and you are told. 4: it is open "
              "to others, and anyone with the link can look. 5: the answers people give come back to the agent that made it."),
}


def render():
    """Every file this script writes: {file name: (svg, its text colour pairs)}."""
    out = {}
    for name, (height, draw, title, desc) in PICTURES.items():
        for theme in THEMES:
            d = Drawing(theme, height)
            draw(d)
            out[f"{name}-{theme}.svg"] = (d.svg(title, desc), d.pairs)
    return out


if __name__ == "__main__":
    OUT.mkdir(parents=True, exist_ok=True)
    for name, (svg, _) in render().items():
        (OUT / name).write_text(svg)
        print(f"docs/img/how/{name}", file=sys.stderr)
