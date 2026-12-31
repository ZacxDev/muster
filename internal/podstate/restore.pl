# Puts back what an earlier container kept in $dir (RestoreCommand).
#
# ONLY THE NEWEST ARCHIVE GOES TO THE REAL PATHS. An older one was left by a wake
# that went on without it, and the agent has worked since: each is unpacked
# whole into a folder of its own on the volume, over nothing and mixed with
# nothing. One made by this very container is not touched: its files are live.
#
# NEITHER VERSION OF A FILE IS LOST. One the container holds a newer version of
# stays, and the agent's is put beside it, unless they are the same.
#
# NO FILE IS EVER HALF THERE. An archive is unpacked aside, each file checked
# against what was recorded of it, and moved into place by one rename.
#
# AN ARCHIVE IS IN THE WAY ONCE. One that cannot be put back whole, or was begun
# three times and never ended, is set aside (<name>.partial.*): what can be is
# put back, and no later wake waits for it.
#
# THE ANSWER IS KEPT (.result) until muster says it has recorded it: one that got
# lost on the way is given again.
my ($root, $proc, $dir, $suffix, $what) = @ARGV;
if (!-d $dir) { print "restored\t0\t0\t0\n"; exit 0 }
open(my $lock, '>>', "$dir/.lock") or do { print "its folder cannot be written\n"; exit 0 };
flock($lock, LOCK_EX | LOCK_NB) or do { print "another restore is still running\n"; exit 0 };
if ($what eq 'recorded') { unlink "$dir/.result"; print -e "$dir/.result" ? "still there\n" : "recorded\n"; exit 0 }
my ($up, $me) = born($proc);
if (!$me) { print "the container's start is unknown\n"; exit 0 }

# done: by archive, [whole, files beside, set aside, folder].
my %done;
for (split /\n/, slurp("$dir/.result")) { my ($name, @is) = split /\t/, $_, -1; $done{$name} = \@is if @is == 4 }
sub settle {
	my ($name, @is) = @_;
	$done{$name} = \@is;
	put("$dir/.result.new", map { join("\t", $_, @{$done{$_}}) . "\n" } sort keys %done) && rename("$dir/.result.new", "$dir/.result")
		or do { print "its answer cannot be kept\n"; exit 0 };
	if ($is[2]) { rename "$dir/$name.$_", "$dir/$name.partial.$_" for qw(tar names) }
	else { unlink "$dir/$name.tar", "$dir/$name.names" }
	unlink "$dir/$name.tries";
}
# begun counts one more try of an archive; false past the third.
sub begun {
	my ($name) = @_;
	my $tries = 0 + (slurp("$dir/$name.tries") || 0);
	return $tries < 3 && put("$dir/$name.tries", $tries + 1);
}
sub listed {
	my ($name) = @_;
	my (@files, @folders);
	for (split /\0/, slurp("$dir/$name.names")) {
		my ($kind, @is) = split /\t/, $_, $_ =~ /^f/ ? 4 : 3;
		if ($kind eq 'f') { push @files, \@is } else { push @folders, \@is }
	}
	return (\@files, \@folders);
}
sub whole { my ($p, $f) = @_; my @s = lstat $p; return @s && !-d _ && $s[9] == $f->[0] && $s[7] == $f->[1] }
sub make { my ($p) = @_; lstat $p; return 1 if -d $p; (my $up = $p) =~ s{/[^/]*\z}{} or return 0; return make($up) && mkdir $p }
sub same {
	my ($a, $b) = @_;
	return -l $a && -l $b && readlink($a) eq readlink($b) if -l $a || -l $b;
	return -s $a == -s $b && system('cmp', '-s', $a, $b) == 0;
}
# move is one rename; onto another filesystem, a copy beside the place first.
sub move {
	my ($from, $to) = @_;
	return 1 if rename $from, $to;
	return 0 unless $! == EXDEV;
	my $by = "$to.muster-new";
	return 1 if system('cp', '-a', $from, $by) == 0 && rename $by, $to;
	unlink $by;
	return 0;
}
sub unpack_to { my ($name, $to) = @_; system('rm', '-rf', $to); return mkdir($to, 0700) && system('tar', '-C', $to, '-xpf', "$dir/$name.tar") == 0 }

sub put_back {
	my ($name) = @_;
	my ($files, $folders) = listed($name);
	my $stage = stage($root);
	my ($ok, $beside) = (@$files > 0, 0);
	unpack_to($name, $stage) or $ok = 0;
	for (@$folders) {
		my ($mode, $p) = @$_;
		my @s = lstat "$root/$p";
		if (!@s) { make("$root/$p") or $ok = 0 }
		elsif (!-d _) { $ok = 0 }
		else { chmod(($s[2] & 07777) | 0700, "$root/$p") }
	}
	for my $f (@$files) {
		my ($from, $to) = ("$stage/$f->[2]", "$root/$f->[2]");
		if (!whole($from, $f)) { $ok = 0; next }
		my @s = lstat $to;
		if (!@s) { (my $in = $to) =~ s{/[^/]*\z}{}; make($in) && move($from, $to) or $ok = 0 }
		elsif (-d _) { $ok = 0 }
		elsif ($s[9] < $f->[0]) { move($from, $to) or $ok = 0 }
		elsif (!same($from, $to)) {
			my $by = "$to$suffix";
			for (my $n = 2; lstat($by) && !same($from, $by); $n++) { $by = "$to$suffix$n" }
			if (lstat $by) { $beside++ } elsif (move($from, $by)) { $beside++ } else { $ok = 0 }
		}
	}
	for (reverse @$folders) { lstat "$root/$_->[1]"; chmod $_->[0], "$root/$_->[1]" if -d _ }
	system('rm', '-rf', $stage);
	return ($ok ? 1 : 0, $beside, $ok ? 0 : 1, '');
}
sub put_aside {
	my ($name) = @_;
	my ($files, $folders) = listed($name);
	my $to = "older-$name";
	if (!-d "$dir/$to") {
		my $ok = unpack_to($name, "$dir/.older") && @$files;
		for (@$files) { $ok = 0 unless whole("$dir/.older/$_->[2]", $_) }
		for (@$folders) { $ok = 0 unless make("$dir/.older/$_->[1]") }
		if (!$ok || !rename("$dir/.older", "$dir/$to")) { system('rm', '-rf', "$dir/.older"); return (0, 0, 1, '') }
	}
	return (0, 0, 0, $to);
}

system('rm', '-rf', stage($root));
my @all = sort { (split /-/, $b)[0] <=> (split /-/, $a)[0] || $b cmp $a }
	grep { $_ !~ /-\Q$me\E\z/ } map { /\A(\d+-\d+x[0-9a-f]{8})\.tar\z/ ? $1 : () } @{names($dir) || []};
my $newest = shift @all;
settle($newest, begun($newest) ? put_back($newest) : (0, 0, 1, '')) if defined $newest;
settle($_, begun($_) ? put_aside($_) : (0, 0, 1, '')) for @all;
my @sum = (0, 0, 0);
for my $is (values %done) { $sum[$_] += $is->[$_] for 0 .. 2 }
print join("\t", 'restored', @sum, sort grep { $_ ne '' } map { $_->[3] } values %done), "\n";
