# Archives into $dir every file and link under $root that this user owns and that
# changed since the container started (its change time, which an unpacked archive
# or a copied old file cannot backdate), except what a rule names (SkipRule),
# and the folders' own modes (KeepCommand).
#
# IT IS KEPT ONLY WHEN PROVED: `tar --compare` reads every file back against the
# archive before the archive gets its name. Anything unreadable, too big, or
# changed meanwhile is a refusal with no archive, and the agent stays awake. An
# older archive of this same container is then dropped, also when there is
# nothing left to keep: it is of a sleep that was called off. One of an earlier
# container stays, for a restore. Its answer names the archive: only muster, which
# keeps that name, knows which one an agent's next container is to get.
#
# <name>.tar holds the files; <name>.names each file's time, size and path, and
# each folder's mode. One keep or restore runs at a time (.lock), also when muster
# stopped waiting for the first.
my ($root, $proc, $dir, $home, $max, $most, $spare, @r) = @ARGV;
my $locked = 0;
sub refuse { unlink map { "$dir/$_" } qw(.files .names .tar) if $locked; print join("\t", 'refused', @_), "\n"; exit 0 }
mkdir $dir, 0700; open(my $lock, '>>', "$dir/.lock") or refuse('no place to keep them');
flock($lock, LOCK_EX | LOCK_NB) or refuse('another keep or restore is still running'); $locked = 1;
my @rules;
while (my ($path, $beside, $only, $kind, $sure, $built) = splice(@r, 0, 6)) {
	push @rules, [qr/\A(?:$path)\z/s, $beside eq '' ? undef : qr/\A(?:$beside)\z/s, $only eq '' ? undef : qr/\A(?:$only)\z/s, $kind, $sure eq 'true', $built eq 'true'];
}
my ($up, $me) = born($proc);
my ($boot) = slurp("$proc/stat") =~ /^btime (\d+)/m; my $hz = 0 + (qx(getconf CLK_TCK) || 0);
refuse("the container's start is unknown") unless $me && $boot && $hz;
my $since = int($boot + $up / $hz) - 2;
tidy($root, $dir);
chdir $root or refuse('no files to look at');
sub holds_git {
	my @q = ($_[0]);
	while (defined(my $d = pop @q)) {
		my $in = names($d) or return 1;
		for my $n (@$in) { return 1 if $n eq '.git'; lstat "$d/$n"; push @q, "$d/$n" if -d _ }
	}
	return 0;
}
sub skipped {
	my ($p, $is, $time, $around) = @_;
	RULE: for my $r (@rules) {
		my ($path, $beside, $only, $kind, $sure, $built) = @$r;
		next unless $p =~ $path;
		next unless $kind eq '*' || $kind eq $is;
		next if $built && $time != 1;
		next if $beside && !grep { $_ =~ $beside } @$around;
		return 1 if $sure || $is ne 'd';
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
		my ($is, $read) = (-l _ ? 'l' : -d _ ? 'd' : -f _ ? 'f' : '', -l _ || -r _ && (!-d _ || -x _));
		next if $is eq '';
		my $mine = $s[4] == $< && $s[10] >= $since;
		next if $is ne 'd' && !$mine;
		next if skipped($p, $is, $s[9], $around);
		if (!$read) { refuse('some of its files cannot be read') if $mine; next }
		if ($is eq 'd') { push @folders, [$s[2] & 07777, $p] if $mine; push @q, $p; next }
		push @files, [$s[9], $s[7], $p]; $count++; $bytes += $s[7];
		my @at = split m{/}, $d; my $deep = index("$d/", "$home/") == 0 ? 1 + split(m{/}, $home) : 3;
		$in{join('/', @at > $deep ? @at[0 .. $deep - 1] : @at)} += $s[7];
	}
}
my $big = (sort { $in{$b} <=> $in{$a} || $a cmp $b } keys %in)[0]; $big = '' unless defined $big; $big =~ s/^\.//; $big =~ s/[\t\n]/?/g;
refuse('too much to keep', $count, $bytes, $big) if $count > $most || $bytes > $max;
sub drop { my ($but) = @_; for (@{names($dir) || []}) { unlink "$dir/$_" if /\A(\d+-\Q$me\E)\.(?:tar|names|tries)\z/ && $1 ne $but } }
if (!$count) { drop(''); print "kept\t0\t0\t\n"; exit 0 }
my $free = (split ' ', (split /\n/, qx(df -Pk '$dir'))[1] || '')[3];
refuse('no room on its disk', $count, $bytes, $big) unless $free && $free > $bytes / 1024 + $count * 2 + $spare;
put("$dir/.files", map { "$_->[2]\0" } @files)
	&& put("$dir/.names", (map { join("\t", 'f', @$_) . "\0" } @files), map { join("\t", 'd', @$_) . "\0" } @folders)
	&& system('tar', '--null', '--no-recursion', '--hard-dereference', '-T', "$dir/.files", '-cpf', "$dir/.tar") == 0
	or refuse('its files could not be archived', $count, $bytes, $big);
system('sh', '-c', 'exec tar -df "$1" >/dev/null', 'sh', "$dir/.tar") == 0 or refuse('the archive does not match the files', $count, $bytes, $big);
system('sync', map { "$dir/$_" } qw(.tar .names));
my $name = time . "-$me";
rename("$dir/.names", "$dir/$name.names") && rename("$dir/.tar", "$dir/$name.tar") or refuse('the archive could not be named');
unlink "$dir/.files"; drop($name);
print "kept\t$count\t$bytes\t$name\n";
