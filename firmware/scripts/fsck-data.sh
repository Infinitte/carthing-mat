# shellcheck disable=SC2148

# self heal the writable partitions
PATH=/usr/bin:/usr/sbin

for _part in /dev/data /dev/settings; do
    [ -b "$_part" ] || continue
    grep -q "^${_part} " /proc/mounts && continue

    e2fsck -p "$_part" > /dev/null 2>&1
    _rc=$?
    if [ "$_rc" -ge 4 ]; then
        msg "fsck: preen failed on ${_part} (rc=${_rc}), trying full auto-fix..."
        echo "FSCK: preen failed on ${_part} (rc=${_rc}), running e2fsck -y" > /dev/kmsg
        e2fsck -y "$_part" > /dev/null 2>&1
        _rc=$?
    fi

    if [ "$_rc" -ge 4 ]; then
        msg "fsck: ${_part} unrecoverable (rc=${_rc}), reformatting..."
        echo "FSCK: ${_part} unrecoverable (rc=${_rc}), reformatting" > /dev/kmsg
        case "$_part" in
            /dev/data) /sbin/reset-data ;;
            /dev/settings) /sbin/reset-settings ;;
        esac
    fi
done
