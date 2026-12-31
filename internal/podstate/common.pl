use strict; use Fcntl ':flock'; use Errno 'EXDEV';
$ENV{LC_ALL} = 'C'; umask 077; open(STDERR, '>', '/dev/null');

sub slurp { open(my $h, '<', $_[0]) or return ''; local $/; my $s = <$h>; return defined $s ? $s : '' }
sub put { my ($f, @l) = @_; open(my $h, '>', $f) or return 0; print $h @l or return 0; return close $h }
sub names { opendir(my $h, $_[0]) or return undef; return [sort grep { $_ ne '.' && $_ ne '..' } readdir $h] }

# AN ARCHIVE'S NAME SAYS WHICH CONTAINER IT IS OF: <time>-<container>, the
# container being its first process' start and its node's boot. Its time only
# tells two of one container apart: no decision rests on a clock. born is this
# container's: that start, and the name.
sub born {
	my ($proc) = @_;
	my ($stat) = slurp("$proc/1/stat") =~ /.*\) (.*)/s;
	my $up = (split ' ', $stat || '')[19];
	my ($boot) = slurp("$proc/sys/kernel/random/boot_id") =~ /^([0-9a-f]{8})/;
	return $up && $boot ? ($up, $up . 'x' . $boot) : ();
}

# Where a restore unpacks before it moves each file into place: under the
# container's own root, so a move is one rename. It holds nothing of the agent's.
sub stage { my ($root) = @_; return (-d "$root/tmp" && -w _ ? "$root/tmp" : $root) . '/.muster-restore' }

# tidy removes what a keep or a restore that was cut off left: half an archive,
# what it had unpacked, and the copy it was making (.moving names it). Under the
# lock.
sub tidy {
	my ($root, $dir) = @_;
	my $copy = slurp("$dir/.moving");
	unlink $copy if $copy =~ /\.muster-new\z/;
	unlink map { "$dir/$_" } qw(.moving .files .names .tar .result.new);
	system('rm', '-rf', stage($root), "$dir/.older");
}
