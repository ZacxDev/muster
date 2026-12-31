# Puts back what an earlier container kept in $dir (RestoreCommand).
#
# ONLY THE ARCHIVE MUSTER NAMES GOES TO THE REAL PATHS ($want: the one its last
# sleep made), and only into a container no older than the start it is for ($age
# seconds). Any other one, whatever its date, was left by a wake that went on
# without it, and the agent has worked since: it is unpacked whole into a folder
# of its own on the volume, over nothing and mixed with nothing. One made by this
# very container is not touched: its files are live.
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
# lost on the way is given again. So is the archive that was put back: a
# container that ends before that takes the files with it, and the next one gets
# them again. An answer has a number; $seen is the last one muster recorded, and
# what that one said is not said again.
my ($root, $proc, $dir, $suffix, $what, $want, $age, $seen) = @ARGV;
if (!-d $dir) { print "restored\t\t0\t0\t0\n"; exit 0 }
open(my $lock, '>>', "$dir/.lock") or do { print "its folder cannot be written\n"; exit 0 };
flock($lock, LOCK_EX | LOCK_NB) or do { print "another restore is still running\n"; exit 0 };
my ($up, $me) = born($proc);
if (!$me) { print "the container's start is unknown\n"; exit 0 }

sub archive { my ($name) = @_; return map { "$dir/$name.$_" } qw(tar names) }
# done: by archive, [whole, files beside, set aside, folder, the container].
# The first line is the answer's number.
my ($number, @lines) = split /\n/, slurp("$dir/.result");
my %done;
for (@lines) { my ($name, @is) = split /\t/, $_, -1; $done{$name} = \@is if @is == 5 }
sub remember {
	if (!%done) { unlink "$dir/.result"; undef $number; return }
	$number = time . "-$$" unless defined $number;
	put("$dir/.result.new", "$number\n", map { join("\t", $_, @{$done{$_}}) . "\n" } sort keys %done) && rename("$dir/.result.new", "$dir/.result")
		or do { print "its answer cannot be kept\n"; exit 0 };
}
if ($what eq 'recorded') {
	# Muster heard this container. What another one was given is not in this one.
	if (grep { $_->[4] ne $me } values %done) { print "another container's\n"; exit 0 }
	for (keys %done) { unlink archive($_) if $done{$_}[0] }
	%done = (); remember();
	print -e "$dir/.result" ? "still there\n" : "recorded\n"; exit 0;
}
if ($want =~ /-\Q$me\E\z/) { print "this container is ending\n"; exit 0 }
sub settle {
	my ($name, @is) = @_;
	$done{$name} = [@is, $me]; remember();
	if ($is[2]) { rename "$dir/$name.$_", "$dir/$name.partial.$_" for qw(tar names) }
	elsif (!$is[0]) { unlink archive($name) }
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
	return 0 unless -s $a == -s $b && open(my $x, '<:raw', $a) && open(my $y, '<:raw', $b);
	my ($n, $m, $p, $q);
	do { $n = read($x, $p, 1 << 20); $m = read($y, $q, 1 << 20) } while ($n && $m && $p eq $q);
	return defined $n && defined $m && $n == 0 && $m == 0;
}
# move is one rename; onto another filesystem, a copy beside the place first.
sub move {
	my ($from, $to) = @_;
	return 1 if rename $from, $to;
	return 0 unless $! == EXDEV;
	my $by = "$to.muster-new";
	return 0 if lstat $by; # the agent's own
	put("$dir/.moving", $by) or return 0;
	my $ok = system('cp', '-a', $from, $by) == 0 && rename $by, $to;
	unlink $by, "$dir/.moving";
	return $ok;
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

tidy($root, $dir);
my $since = (split ' ', slurp("$proc/uptime") || '')[0]; my $hz = 0 + (qx(getconf CLK_TCK) || 0);
my $fresh = $since && $hz && $since - $up / $hz <= $age;
my $heard = defined $number && $number eq $seen;
for (keys %done) {
	my $is = $done{$_};
	# Put back into a container that is gone: again, or into this one never.
	if ($is->[0] && $is->[4] ne $me && $_ eq $want && -e "$dir/$_.tar") { delete $done{$_}; next }
	unlink archive($_) if $is->[0] && ($heard || $is->[4] ne $me);
	if ($heard) { delete $done{$_} } else { $is->[4] = $me }
}
undef $number if $heard;
remember();
my @all = sort grep { $_ !~ /-\Q$me\E\z/ && !$done{$_} } map { /\A(\d+-\d+x[0-9a-f]{8})\.tar\z/ ? $1 : () } @{names($dir) || []};
for (sort { ($b eq $want) <=> ($a eq $want) } @all) {
	settle($_, !begun($_) ? (0, 0, 1, '') : $_ eq $want && $fresh ? put_back($_) : put_aside($_));
}
my @sum = (0, 0, 0);
for my $is (values %done) { $sum[$_] += $is->[$_] for 0 .. 2 }
print join("\t", 'restored', defined $number ? $number : '', @sum, sort grep { $_ ne '' } map { $_->[3] } values %done), "\n";
