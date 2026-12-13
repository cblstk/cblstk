#!/bin/sh
# cblstk update.sh: update cblstk to a release, the latest by default, and
# restart cblstk.service. Servers keep running. The same as
# install.sh --update, which must sit next to this script.
#
#   sudo sh update.sh            the latest release
#   sudo sh update.sh v0.3.0     that release
set -eu

case ${1-} in
v[0-9]*)
	v=$1
	shift
	set -- --version "$v" "$@"
	;;
esac
exec sh "$(dirname -- "$0")/install.sh" --update "$@"
