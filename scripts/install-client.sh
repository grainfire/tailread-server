#!/bin/sh
set -eu
cd "$(dirname "$0")"
case $(uname -s) in Darwin) os=darwin;; Linux) os=linux;; *) exit 1;; esac
case $(uname -m) in arm64|aarch64) arch=arm64;; x86_64|amd64) arch=amd64;; *) exit 1;; esac
case ${1:-all} in
  codex|gemini) dirs=".agents";;
  claude) dirs=".claude";;
  all) dirs=".agents .claude";;
  *) echo "usage: sh install.sh [codex|gemini|claude|all]"; exit 1;;
esac
put(){
 if [ -e "$2" ] || [ -L "$2" ]; then
  cmp -s "$1" "$2" || { echo "Existing file differs, leaving it untouched: $2"; exit 1; }
 else
  mkdir -p "$(dirname "$2")"
  install -m "$3" "$1" "$2"
 fi
}
put "bin/$os-$arch" "$HOME/.local/bin/tailread" 755
for dir in $dirs; do
 put tailread/SKILL.md "$HOME/$dir/skills/tailread/SKILL.md" 644
done
echo 'Installed. Include $HOME/.local/bin in your agent PATH.'
tailread="$HOME/.local/bin/tailread"
if "$tailread" setup -show 2>/dev/null; then
 "$tailread" status
elif [ -t 0 ]; then
 "$tailread" setup || echo "The client is installed but has no hub yet. Run: $tailread setup"
else
 echo "Next, connect to your hub. Run: $tailread setup -yes"
fi
