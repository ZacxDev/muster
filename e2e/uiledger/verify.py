#!/usr/bin/env python3
"""Verify a UI-ledger capture run and print the ledger's tables.

    python3 e2e/uiledger/verify.py <run dir>

The capture spec (ui-ledger.spec.ts) only ATTEMPTS states and notes each attempt
in <run dir>/findings.tsv. This script decides what is proved:

1. A shot md5-identical to its view's default at the same viewport is a gap.
2. A shot that differs from the default only OUTSIDE the view's own content —
   the sidebar's lists, the switcher dock, a badge — is a gap too: it shows the
   shell changing, not the view's state. The content region is the part right
   of the 290 px sidebar and within the first 900 px on desktop, and below the
   64 px top bar and above the dock (y 64..780) on mobile. It is compared with
   ImageMagick (`magick compare -metric AE`, exact pixels); run this under
   `nix-shell -p imagemagick` or anywhere `magick` is on PATH.
   Thresholds, in differing pixels inside that region: under 5 for focus,
   hover, error and loading (a focus ring alone is ~100-200 px); under 1000 for
   desktop empty and 100 for mobile empty, because the empty-database server's
   dock reads "No other recent sessions" inside the desktop region (measured:
   484 px on every empty view whose content was otherwise the same).
3. The OVERRIDES below, each with the measurement behind it.

Sidebar views (sb-*) skip step 2: the sidebar IS their content.

It writes <run dir>/verified.json, <run dir>/matrix.md and <run dir>/gaps.md
(the tables docs/ui-ledger.md carries) and prints a per-view summary.
"""
import collections
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys

STATES = ['default', 'focus', 'hover', 'disabled', 'error', 'empty', 'loading']

# (slug, viewport or '*', state) -> (verdict, reason). Each is a measurement the
# two automatic checks cannot make (they see pixels, not meaning), or a row the
# committed spec now records differently from an older attempt in the run.
OVERRIDES = {
    ('account', '*', 'error'): ('gap', 'a failed save (branding, 500) shows no message: read by eye, the shot differed only by the typed name and the scroll'),
    ('account-tokens', '*', 'error'): ('gap', 'every input is accepted: a 120-character name is cut to the limit and the key CREATED (the one-time key screen), so no refusal exists to show'),
    ('admin-invites', '*', 'error'): ('n/a', 'the form is one fixed list of lifetimes (a select); no input it takes can be refused'),
    # The mobile default listed a key that an older spec's desktop error attempt
    # created; the committed spec creates none, so its default has no key and
    # this empty is the same content.
    ('account-tokens', 'mobile', 'empty'): ('gap', 'the seeded install has no access keys either: the empty install draws the same content'),
}

VIEWS = [
    # slug, route, name, server
    ('login', '/login', 'Sign-in form', 'P, signed out'),
    ('agents-home', '/agents', 'Agents home (lands on the session opened last)', 'P'),
    ('agents-docs-sweeper', '/agents/{name}', 'Agent chat', 'P'),
    ('tasks', '/tasks', 'Tasks board', 'P'),
    ('task-detail', '/tasks/{id}', 'Task detail', 'P'),
    ('account', '/account', 'Account', 'P'),
    ('account-credentials', '/account/credentials', 'Account → AI accounts', 'P'),
    ('account-tokens', '/account/tokens', 'Account → Access keys', 'P'),
    ('account-features', '/account/features', 'Account → Features', 'P'),
    ('account-hosts', '/account/hosts', 'Account → Hosts (join a machine)', 'P'),
    ('account-apps', '/account/apps', 'Account → Apps', 'P'),
    ('account-teams', '/account/teams', 'Account → Teams', 'G'),
    ('account-passkeys', '/account/passkeys', 'Account → Passkeys', 'G'),
    ('attention', '/attention', 'Asks queue', 'P'),
    ('attention-ask', '/attention/asks/{id}', 'One ask', 'P'),
    ('answers', '/answers', 'Answer attempts', 'P'),
    ('pages', '/pages', 'Pages list', 'P'),
    ('page-detail', '/pages/{id}', 'One page', 'P'),
    ('flows', '/flows', 'Browser tasks', 'P'),
    ('plugins', '/plugins', 'Plugins', 'P'),
    ('rules', '/rules', 'Routing rules', 'P'),
    ('usage', '/usage', 'Chief usage', 'P'),
    ('officers', '/officers', 'Officers', 'P'),
    ('officers-new', '/officers/new', 'New officer wizard', 'P'),
    ('officers-spawns', '/officers/spawns', 'Officer sessions (spawns)', 'P'),
    ('officer-detail', '/officers/{officer}', 'One officer', 'P'),
    ('officer-edit', '/officers/{officer}/edit', 'Officer edit form', 'P'),
    ('morning', '/morning', 'Morning report', 'P'),
    ('morning-date', '/morning/{date}', 'Morning report by date', 'P'),
    ('share', '/share', 'Share target (new task sheet)', 'P'),
    ('connectors', '/connectors', 'Connectors tab', 'P'),
    ('admin-apps', '/admin/apps', 'Admin → Apps', 'P'),
    ('admin-users', '/admin/users', 'Admin → Users', 'G'),
    ('admin-invites', '/admin/invites', 'Admin → Invites', 'G'),
    ('admin-teams', '/admin/teams', 'Admin → Teams', 'G'),
    ('team-detail', '/teams/{id}', 'Team members', 'G'),
    ('team-chief', '/teams/{id}/chief', 'Team chief', 'G'),
    ('team-connectors', '/teams/{id}/connectors', 'Team connector requests', 'G'),
    ('team-hosts', '/teams/{id}/hosts', 'Team hosts', 'G'),
    ('team-officers', '/teams/{id}/officers', 'Team officer types', 'G'),
    ('team-plugins', '/teams/{id}/plugins', 'Team viewer plugins', 'G'),
    ('invite-page', '/invite#<token>', 'Invite redemption', 'G, signed out'),
    ('auth-claim', '/auth/claim#<token>', 'Claim the admin account', 'G, signed out'),
    ('auth-reset', '/auth/reset#<token>', 'Password reset', 'G, signed out'),
    ('mirror-view', '/mirror/view', 'Rendered session view', 'P + fake host'),
    ('mirror-terminal', '/mirror/terminal', 'Mirror terminal', 'P + fake host'),
    ('sb-dt-agents', '(shell)', 'Sidebar rail, Agents tab', 'P, desktop'),
    ('sb-dt-officers', '(shell)', 'Sidebar rail, Officers tab', 'P, desktop'),
    ('sb-dt-asks', '(shell)', 'Sidebar rail, Asks tab', 'P, desktop'),
    ('sb-mobile-drawer-open', '(shell)', 'Mobile drawer open (Agents)', 'P, mobile'),
    ('sb-mobile-drawer-officers', '(shell)', 'Mobile drawer, Officers tab', 'P, mobile'),
    ('sb-mobile-drawer-asks', '(shell)', 'Mobile drawer, Asks tab', 'P, mobile'),
    ('sb-mobile-drawer-closed', '(shell)', 'Mobile drawer closed', 'P, mobile'),
]


def md5(p):
    with open(p, 'rb') as f:
        return hashlib.md5(f.read()).hexdigest()


def content_diff(default, shot, vp):
    """Differing pixels between the two shots inside the view's content region."""
    geo = '1150x900+290+0' if vp == 'desktop' else '390x716+0+64'
    crops = []
    for i, src in enumerate((default, shot)):
        out = f'{shot}.crop{i}.png'
        subprocess.run(['magick', src, '-crop', geo, '+repage', out], check=True)
        crops.append(out)
    try:
        r = subprocess.run(['magick', 'compare', '-metric', 'AE', crops[0], crops[1], 'null:'], capture_output=True, text=True)
        # AE prints "<n>" or "<n> (<normalised>)" on stderr; exit 1 just means "different".
        m = re.match(r'\s*([0-9.e+]+)', r.stderr)
        if not m:
            raise RuntimeError(f'magick compare said: {r.stderr.strip()}')
        return float(m.group(1))
    finally:
        for c in crops:
            os.remove(c)


def norm(st, verdict, why):
    """Rows an older spec version noted, read as the committed spec records them."""
    # The shell's review badge (/ui/tasks/review-count) was once counted as a
    # view's own partial. Measured: holding or failing it alone left every such
    # view md5-identical; the committed spec classes it as shell.
    if re.search(r'(held|500): /ui/tasks/review-count$', why):
        if st == 'loading':
            return 'n/a', 'server-rendered in one response; its only lazy fetch is the shell review badge (held: no change, md5-identical)'
        if st == 'error':
            return 'gap', 'server-rendered in one response with no input to reject (failing the shell review badge changed nothing, md5-identical); a failed read here needs a database fault'
    # Focus/hover once fell back to "the first focusable in the content" when a
    # view named no target; the committed spec records that as n/a.
    if st in ('focus', 'hover') and '(first-in-content)' in why:
        return 'n/a', 'the view names no primary control (or main row) of its own'
    if st in ('focus', 'hover') and why in ('no focusable control in the content', 'nothing in the content to hover'):
        return 'n/a', 'the view names no primary control (or main row) of its own'
    why = why.replace('/ui/tasks/review-count,', '').replace(' (sel)', '')
    why = re.sub(r'[\w.+-]+@[\w.-]+', '<email>', why)
    why = re.sub(r'(ledger-ask-)[a-z0-9]+', r'\1<stamp>', why)
    why = re.sub(r'details#mt-[0-9a-f]+', 'details', why)
    return verdict, why


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    rd = sys.argv[1]
    if not shutil.which('magick'):
        sys.exit('verify.py: ImageMagick `magick` is not on PATH (try: nix-shell -p imagemagick --run "python3 e2e/uiledger/verify.py <run dir>")')

    # findings.tsv: the last note for a (view, viewport, state) wins, so a
    # targeted re-run of a view replaces its earlier rows.
    rows = collections.OrderedDict()
    for line in open(os.path.join(rd, 'findings.tsv')):
        parts = line.rstrip('\n').split('\t')
        if len(parts) < 4 or parts[0].startswith('#'):
            continue
        rows[tuple(parts[:3])] = (parts[3], parts[4] if len(parts) > 4 else '')

    res = {}
    for (slug, vp, st), (out, why) in rows.items():
        out, why = norm(st, out, why)
        f = os.path.join(rd, slug, f'{st}-{vp}.png')
        d = os.path.join(rd, slug, f'default-{vp}.png')
        verdict, reason = out, why
        if out == 'shot':
            if not os.path.exists(f):
                verdict, reason = 'gap', 'noted as shot, but no file'
            elif st == 'default':
                verdict = 'captured'
            elif not os.path.exists(d):
                verdict, reason = 'gap', 'no default to compare with'
            elif md5(f) == md5(d):
                verdict, reason = 'gap', f'identical to the default (md5) (tried: {why})'
            elif slug.startswith('sb-'):
                verdict = 'captured'
            else:
                n = content_diff(d, f, vp)
                lim = 1000 if (st == 'empty' and vp == 'desktop') else (100 if st == 'empty' else 5)
                if n < lim:
                    verdict, reason = 'gap', f'differs from the default only outside the view\'s own content ({int(n)} px inside it) (tried: {why})'
                else:
                    verdict = 'captured'
        for key in ((slug, vp, st), (slug, '*', st)):
            if key in OVERRIDES:
                verdict, reason = OVERRIDES[key]
                break
        res.setdefault(slug, {}).setdefault(vp, {})[st] = (verdict, reason)

    json.dump(res, open(os.path.join(rd, 'verified.json'), 'w'), indent=1)

    # The ledger's tables.
    matrix = ['| View | Route | Server | ' + ' | '.join(STATES) + ' |', '|---|---|---|' + '---|' * len(STATES)]
    gaps = collections.OrderedDict()
    summary, total = [], collections.Counter()
    for slug, route, name, srv in VIEWS:
        if slug not in res:
            summary.append(f'{slug}: NOT IN THIS RUN')
            continue
        row = [f'`{slug}` {name}', f'`{route}`', srv]
        cap, na, gp = [], [], []
        for st in STATES:
            cells = [(vp[0], *res[slug][vp][st]) for vp in ('desktop', 'mobile') if vp in res[slug] and st in res[slug][vp]]
            vs = {v for _, v, _ in cells}
            row.append(vs.pop() if len(vs) == 1 else ' / '.join(f'{ab}: {v}' for ab, v, _ in cells))
            for ab, v, why in cells:
                total[v] += 1
                if v == 'gap':
                    gaps.setdefault((slug, st, why), []).append('desktop' if ab == 'd' else 'mobile')
            if st == 'default':
                continue
            got = [v for _, v, _ in cells]
            if 'captured' in got:
                cap.append(st if all(v == 'captured' for v in got) else st + '(' + ','.join(ab for ab, v, _ in cells if v == 'captured') + ')')
            elif got and all(v == 'n/a' for v in got):
                na.append(st)
            elif got:
                gp.append(st)
        matrix.append('| ' + ' | '.join(row) + ' |')
        summary.append(f'{slug}: captured={",".join(cap) or "-"} | n/a={",".join(na) or "-"} | gap={",".join(gp) or "-"}')
    g = ['| View | State | Viewport | Reason |', '|---|---|---|---|']
    for (slug, st, why), vps in gaps.items():
        g.append(f'| `{slug}` | {st} | {", ".join(vps)} | {why.replace("|", "/")} |')
    open(os.path.join(rd, 'matrix.md'), 'w').write('\n'.join(matrix) + '\n')
    open(os.path.join(rd, 'gaps.md'), 'w').write('\n'.join(g) + '\n')
    print('\n'.join(summary))
    print(dict(total))


if __name__ == '__main__':
    main()
