package podstate

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ---------------------------------------------------------------------------
// FILES OUTSIDE THE VOLUME
// ---------------------------------------------------------------------------

// KeepDir is where a sleeping agent's files from outside its volume are: on the
// volume, beside its workspace and never in it.
const KeepDir = "/data/muster-kept"

// The bounds of one archive. Past them the agent stays awake.
const (
	KeepMaxBytes = 512 << 20
	KeepMaxFiles = 50_000
	// KeepTimeout bounds making and checking one, RestoreTimeout putting one back.
	KeepTimeout    = 60 * time.Second
	RestoreTimeout = 90 * time.Second
	// keepSpareKB is what must stay free on the volume beside the archive.
	keepSpareKB = 256 << 10
)

// KeptSuffix ends the agent's version of a file the new container holds a newer
// one of; both are there after a wake.
const KeptSuffix = ".kept"

// SkipRule is one thing a sleep does not carry.
//
// 🔴 EVERYTHING ELSE IS KEPT, AND A RULE NAMES ONE THING EXACTLY. Path matches
// the whole path, never a beginning: `/tmp/go-build-fix` is the agent's work,
// `/tmp/go-build123` is Go's. And unless Sure, a folder that holds a .git
// anywhere is kept whatever it is called.
type SkipRule struct {
	// Path is a regular expression for the whole path, relative to the root
	// ("./tmp/x"); Go and Perl read it the same.
	Path string
	// Beside, when set, must match a name in the same folder: the manifest the
	// thing is built again from.
	Beside string
	// Only, when set, must match every name directly in the folder.
	Only string
	// Sure: nothing an agent wrote can be in it, so it is not looked through.
	Sure bool
	// Built: Nix made it, which it marks with the time 1; a copy or a folder of
	// the agent's has another.
	Built bool
	// Doc is how docs/provisioner.md names it, and Like a path it matches.
	Doc, Like string
}

// SkipRules is every rule, for an image whose home is home.
func SkipRules(home string) []SkipRule {
	h := `\.` + regexp.QuoteMeta(strings.TrimRight(home, "/"))
	like := "." + strings.TrimRight(home, "/")
	return []SkipRule{
		// Not the container's own files.
		{Path: `\./proc`, Sure: true, Doc: "/proc", Like: "./proc"},
		{Path: `\./sys`, Sure: true, Doc: "/sys", Like: "./sys"},
		{Path: `\./data`, Sure: true, Doc: "/data", Like: "./data"},
		// Nix: a store path is named by its hash.
		{Path: `\./nix/store/[0-9a-z]{32}-[^/]+`, Sure: true, Built: true, Doc: "/nix/store", Like: "./nix/store/0123456789abcdfghijklmnpqrsvwxyz-hello"},
		{Path: `\./nix/store/\.links`, Sure: true, Doc: "/nix/store", Like: "./nix/store/.links"},
		{Path: `\./nix/var/nix`, Doc: "/nix/var/nix", Like: "./nix/var/nix"},
		{Path: h + `/\.nix-(profile|defexpr|channels)`, Doc: "~/.nix-profile", Like: like + "/.nix-defexpr"},
		{Path: h + `/\.local/state/nix`, Doc: "~/.local/state/nix", Like: like + "/.local/state/nix"},
		// Caches their own tool fills again.
		{Path: h + `/\.cache/(go-build|pip|uv|yarn|pnpm|node|node-gyp|corepack|ms-playwright|puppeteer|nix|deno|typescript)`,
			Doc: "~/.cache", Like: like + "/.cache/pip"},
		{Path: h + `/\.npm/_(cacache|logs|npx)`, Doc: "~/.npm", Like: like + "/.npm/_cacache"},
		{Path: h + `/go/pkg/mod`, Doc: "~/go/pkg/mod", Like: like + "/go/pkg/mod"},
		{Path: h + `/\.cargo/registry/(cache|src)`, Doc: "~/.cargo/registry", Like: like + "/.cargo/registry/src"},
		// What the image's own programs leave in /tmp.
		{Path: `\./tmp/go-build[0-9]+`, Only: `b[0-9]+`, Doc: "/tmp/go-build", Like: "./tmp/go-build123"},
		{Path: `\./tmp/node-compile-cache`, Only: `v[0-9]+\..*`, Doc: "/tmp/node-compile-cache", Like: "./tmp/node-compile-cache"},
		{Path: `\./tmp/\.bun-[0-9]+-[0-9a-f]+\.so`, Doc: "/tmp/.bun-", Like: "./tmp/.bun-1000-313f968638ad6da0.so"},
		// Built again from the file beside them.
		{Path: `\./.*/node_modules`, Beside: `package\.json|package-lock\.json|yarn\.lock|pnpm-lock\.yaml|bun\.lockb?`,
			Doc: "node_modules", Like: "./tmp/app/node_modules"},
		{Path: `\./.*/target`, Beside: `Cargo\.toml|pom\.xml`, Doc: "target", Like: "./tmp/app/target"},
		{Path: `\./.*/\.venv`, Beside: `requirements\.txt|pyproject\.toml|uv\.lock|poetry\.lock|Pipfile(\.lock)?|setup\.py`,
			Doc: ".venv", Like: "./tmp/app/.venv"},
		{Path: `\./.*/__pycache__`, Beside: `[^/]*\.py`, Only: `[^/]*\.pyc`, Doc: "__pycache__", Like: "./tmp/app/__pycache__"},
	}
}

// Refused is why files were not kept; its text names no file.
type Refused struct {
	Why string
	// Files and Bytes are what there was to keep, 0 when it was not counted;
	// Folder holds the most of it.
	Files, Bytes int64
	Folder       string
}

func (r *Refused) Error() string {
	if r.Files > 0 {
		return fmt.Sprintf("%s: %d files, %d bytes", r.Why, r.Files, r.Bytes)
	}
	return r.Why
}

// KeepCommand is the command that keeps root's files in dir.
func KeepCommand(root, dir, home string, maxBytes, maxFiles int64) []string {
	cmd := []string{"perl", "-e", keepScript, root, dir, "." + strings.TrimRight(home, "/"), strconv.FormatInt(maxBytes, 10),
		strconv.FormatInt(maxFiles, 10), strconv.Itoa(keepSpareKB)}
	for _, r := range SkipRules(home) {
		cmd = append(cmd, r.Path, r.Beside, r.Only, strconv.FormatBool(r.Sure), strconv.FormatBool(r.Built))
	}
	return cmd
}

// Kept reads KeepCommand's answer; the error of a refusal is a *Refused.
func Kept(out string) (files, size int64, err error) {
	f := strings.Split(strings.TrimRight(out, "\n"), "\t")
	num := func(i int) int64 {
		if i >= len(f) {
			return -1
		}
		n, err := strconv.ParseInt(f[i], 10, 64)
		if err != nil {
			return -1
		}
		return n
	}
	switch {
	case f[0] == "kept" && num(1) >= 0 && num(2) >= 0:
		return num(1), num(2), nil
	case f[0] == "refused" && len(f) >= 2:
		r := &Refused{Why: f[1], Files: max(num(2), 0), Bytes: max(num(3), 0)}
		if len(f) > 4 {
			r.Folder = strings.Map(func(c rune) rune {
				if unicode.IsControl(c) || c == unicode.ReplacementChar {
					return '?'
				}
				return c
			}, strings.ToValidUTF8(f[4], "?"))
			if rs := []rune(r.Folder); len(rs) > 120 {
				r.Folder = string(rs[:120]) + "…"
			}
		}
		return 0, 0, r
	}
	return 0, 0, fmt.Errorf("podstate: keeping the files gave no answer")
}

// Restored is what a wake put back.
type Restored struct {
	// Archives were put back whole. Beside is how many files were put beside a
	// newer one (KeptSuffix). Aside is how many archives could not be put back
	// whole: what could be is back, and each stays in KeepDir, not tried again.
	Archives, Beside, Aside int
}

// RestoreCommand is the command that puts dir's archives back under root.
func RestoreCommand(root, dir string) []string {
	return []string{"perl", "-e", restoreScript, root, dir, KeptSuffix}
}

// ReadRestored reads RestoreCommand's answer.
func ReadRestored(out string) (r Restored, err error) {
	if _, err := fmt.Sscanf(out, "restored %d %d %d", &r.Archives, &r.Beside, &r.Aside); err != nil {
		return Restored{}, fmt.Errorf("podstate: putting the files back: %q", strings.TrimSpace(out))
	}
	return r, nil
}

// keepScript archives into $dir every file and link under $root that this user
// owns and that changed since the container started (its change time, which an
// unpacked archive or a copied old file cannot backdate), except what a rule
// names (SkipRule), and the folders' own modes.
//
// 🔴 IT IS KEPT ONLY WHEN PROVED: `tar --compare` reads every file back against
// the archive before the archive gets its name. Anything unreadable, too big,
// or changed meanwhile is a refusal with no archive, and the agent stays awake.
// An older archive of this same container is then dropped, also when there is
// nothing left to keep: it is of a sleep that was called off. One of an earlier
// container stays, for restoreScript.
//
// <time>-<container>.tar holds the files; .names each file's time and path, and
// each folder's mode. One keep or restore runs at a time (.lock), also when muster
// stopped waiting for the first.
const keepScript = `use strict; use Fcntl ':flock';
my ($root, $dir, $home, $max, $most, $spare, @r) = @ARGV;
$ENV{LC_ALL} = 'C'; umask 077; open(STDERR, '>', '/dev/null');
my $locked = 0;
sub refuse { unlink map { "$dir/$_" } qw(.files .names .tar) if $locked; print join("\t", 'refused', @_), "\n"; exit 0 }
mkdir $dir, 0700; open(my $lock, '>>', "$dir/.lock") or refuse('no place to keep them');
flock($lock, LOCK_EX | LOCK_NB) or refuse('another keep or restore is still running'); $locked = 1;
my @rules;
while (my ($path, $beside, $only, $sure, $built) = splice(@r, 0, 5)) {
	push @rules, [qr/\A(?:$path)\z/s, $beside eq '' ? undef : qr/\A(?:$beside)\z/s, $only eq '' ? undef : qr/\A(?:$only)\z/s, $sure eq 'true', $built eq 'true'];
}
sub slurp { open(my $h, '<', $_[0]) or return ''; local $/; return scalar(<$h>) }
my ($stat) = slurp('/proc/1/stat') =~ /.*\) (.*)/s; my $up = (split ' ', $stat || '')[19];
my ($boot) = slurp('/proc/stat') =~ /^btime (\d+)/m; my $hz = 0 + (qx(getconf CLK_TCK) || 0);
refuse("the container's start is unknown") unless $up && $boot && $hz;
my $since = int($boot + $up / $hz) - 2;
chdir $root or refuse('no files to look at');
sub names { opendir(my $h, $_[0]) or return undef; return [sort grep { $_ ne '.' && $_ ne '..' } readdir $h] }
sub holds_git {
	my @q = ($_[0]);
	while (defined(my $d = pop @q)) {
		my $in = names($d) or return 1;
		for my $n (@$in) { return 1 if $n eq '.git'; lstat "$d/$n"; push @q, "$d/$n" if -d _ }
	}
	return 0;
}
sub skipped {
	my ($p, $isdir, $time, $around) = @_;
	RULE: for my $r (@rules) {
		my ($path, $beside, $only, $sure, $built) = @$r;
		next unless $p =~ $path;
		next if $built && $time != 1;
		next if $beside && !grep { $_ =~ $beside } @$around;
		return 1 if $sure || !$isdir;
		if ($only) { my $in = names($p) or next; for (@$in) { next RULE unless $_ =~ $only } }
		return 1 unless holds_git($p);
	}
	return 0;
}
my (@files, @folders, %in); my ($count, $bytes) = (0, 0);
my @q = ('.'); push @q, './dev/shm' if -d './dev/shm';
while (defined(my $d = pop @q)) {
	my $around = names($d) or next;
	for my $n (@$around) {
		my $p = "$d/$n"; next if $p eq './dev';
		my @s = lstat $p or next;
		my ($isdir, $keep, $read) = (-d _, -f _ || -l _, -l _ || -r _ && (!-d _ || -x _));
		next unless $isdir || $keep;
		my $mine = $s[4] == $< && $s[10] >= $since;
		next if $keep && !$mine;
		next if skipped($p, $isdir, $s[9], $around);
		if (!$read) { refuse('some of its files cannot be read') if $mine; next }
		if ($isdir) { push @folders, [$s[2] & 07777, $p] if $mine; push @q, $p; next }
		push @files, [$s[9], $p]; $count++; $bytes += $s[7];
		my @at = split m{/}, $d; my $deep = index("$d/", "$home/") == 0 ? 1 + split(m{/}, $home) : 3;
		$in{join('/', @at > $deep ? @at[0 .. $deep - 1] : @at)} += $s[7];
	}
}
my $big = (sort { $in{$b} <=> $in{$a} || $a cmp $b } keys %in)[0]; $big = '' unless defined $big; $big =~ s/^\.//; $big =~ s/[\t\n]/?/g;
refuse('too much to keep', $count, $bytes, $big) if $count > $most || $bytes > $max;
sub drop { my ($but) = @_; for (@{names($dir) || []}) { unlink "$dir/$_" if /\A(\d+-\Q$up\E)\.(?:tar|names|tries)\z/ && $1 ne $but } }
if (!$count) { drop(''); print "kept\t0\t0\n"; exit 0 }
my $free = (split ' ', (split /\n/, qx(df -Pk '$dir'))[1] || '')[3];
refuse('no room on its disk', $count, $bytes, $big) unless $free && $free > $bytes / 1024 + $count * 2 + $spare;
sub put { my ($f, @l) = @_; open(my $h, '>', "$dir/$f") or return 0; print $h @l or return 0; return close $h }
put('.files', map { "$_->[1]\0" } @files) && put('.names', (map { "f\t$_->[0]\t$_->[1]\0" } @files), map { "d\t$_->[0]\t$_->[1]\0" } @folders)
	&& system('tar', '--null', '--no-recursion', '--hard-dereference', '-T', "$dir/.files", '-cpf', "$dir/.tar") == 0
	or refuse('its files could not be archived', $count, $bytes, $big);
system('sh', '-c', 'exec tar -df "$1" >/dev/null', 'sh', "$dir/.tar") == 0 or refuse('the archive does not match the files', $count, $bytes, $big);
system('sync', map { "$dir/$_" } qw(.tar .names));
my $name = time . "-$up";
rename("$dir/.names", "$dir/$name.names") && rename("$dir/.tar", "$dir/$name.tar")
	or refuse('the archive could not be named');
unlink "$dir/.files"; drop($name);
print "kept\t$count\t$bytes\n";
`

// restoreScript puts every archive in $dir back under $root, oldest first, and
// deletes each once it is back whole.
//
// 🔴 NEITHER VERSION OF A FILE IS LOST. One the container holds a newer version
// of stays, and the agent's is put beside it, unless they are the same.
//
// 🔴 AN ARCHIVE IS IN THE WAY ONCE. One that cannot be put back whole, or was
// begun three times and never ended, is set aside (<name>.partial.*): what can
// be is put back, and no later wake waits for it. Whether it is whole is read
// off the files, not off tar, which passes over some it cannot write. The files
// come first, then the folders' own modes: a read-only one would refuse its files.
const restoreScript = `use strict; use Fcntl ':flock';
my ($root, $dir, $suffix) = @ARGV;
$ENV{LC_ALL} = 'C'; umask 077; open(STDERR, '>', '/dev/null');
if (!-d $dir) { print "restored 0 0 0\n"; exit 0 }
open(my $lock, '>>', "$dir/.lock") or do { print "its folder cannot be written\n"; exit 0 };
flock($lock, LOCK_EX | LOCK_NB) or do { print "another restore is still running\n"; exit 0 };
sub slurp { open(my $h, '<', $_[0]) or return ''; local $/; my $s = <$h>; return defined $s ? $s : '' }
sub put { my ($f, @l) = @_; open(my $h, '>', $f) or return 0; print $h @l; return close $h }
sub same {
	my ($a, $b) = @_;
	return -l $a && -l $b && readlink($a) eq readlink($b) if -l $a || -l $b;
	return system('cmp', '-s', $a, $b) == 0;
}
opendir(my $h, $dir) or do { print "its folder cannot be read\n"; exit 0 };
my @all = map { /\A(\d+-\d+)\.tar\z/ ? $1 : () } readdir $h;
my ($back, $beside, $aside) = (0, 0, 0);
for my $name (sort { (split /-/, $a)[0] <=> (split /-/, $b)[0] } @all) {
	my $at = "$dir/$name"; my $tries = 0 + (slurp("$at.tries") || 0); my $ok = $tries < 3;
	if ($ok) {
		put("$at.tries", $tries + 1);
		my (@met, @folders, %time);
		for (split /\0/, slurp("$at.names")) {
			my ($kind, $n, $p) = split /\t/, $_, 3;
			if ($kind eq 'd') { push @folders, [$n, $p]; next }
			$time{$p} = $n; my @s = lstat "$root/$p" or next;
			push @met, $p unless -d _ || $s[9] < $n;
		}
		$ok = system('tar', '-C', $root, '--keep-newer-files', '--warning=no-ignore-newer', '-xpf', "$at.tar") == 0 && %time;
		my %met = map { $_ => 1 } @met;
		for my $p (keys %time) { my @s = lstat "$root/$p"; $ok = 0 unless @s && !-d _ && ($met{$p} || $s[9] == $time{$p}) }
		for (@folders) { lstat "$root/$_->[1]"; -e _ || mkdir "$root/$_->[1]"; lstat "$root/$_->[1]"; $ok = 0 unless -d _ }
		if (@met) {
			my $end = $suffix;
			for (my $n = 2; grep { lstat "$root/$_$end" } @met; $n++) { $end = "$suffix$n" }
			put("$at.met", map { "$_\0" } @met);
			$ok = system('tar', '-C', $root, '--null', '-T', "$at.met", '--transform', "s,\$,$end,SH", '-xpf', "$at.tar") == 0 && $ok;
			unlink "$at.met";
			for (@met) {
				next unless lstat "$root/$_$end";
				if (same("$root/$_", "$root/$_$end")) { unlink "$root/$_$end" } else { $beside++ }
			}
		}
		for (reverse @folders) { lstat "$root/$_->[1]"; chmod $_->[0], "$root/$_->[1]" if -d _ }
	}
	unlink "$at.tries";
	if ($ok) { unlink "$at.tar", "$at.names"; $back++ }
	else { rename "$at.$_", "$at.partial.$_" for qw(tar names); $aside++ }
}
print "restored $back $beside $aside\n";
`
