#!/bin/bash
# VirtAgentOS P0 end-to-end verification against a deployed virtagentd.
# Requires: virtagent, libvirt, qemu, python3, file, curl.
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
V="${VIRTAGENT_BIN:-$(command -v virtagent || echo "$ROOT/artifacts/bin/virtagent")}"
SERVER="${VIRTAGENT_SERVER:-http://127.0.0.1:8080}"
API="$SERVER/api/v1"
ADMIN_USER="${VIRTAGENT_ADMIN_USER:-admin}"
ADMIN_PASS="${VIRTAGENT_ADMIN_PASSWORD:-virtagent123}"
TMPDIR="$(mktemp -d)"
trap 'rm -rf "$TMPDIR"' EXIT

pass=0; fail=0
ok() { echo "PASS: $1"; pass=$((pass+1)); }
bad() { echo "FAIL: $1"; fail=$((fail+1)); }
VCMD() { "$V" --server "$SERVER" "$@"; }

echo "VirtAgentOS E2E verification (server=$SERVER, cli=$V)"
VCMD login -u "$ADMIN_USER" -p "$ADMIN_PASS" >/dev/null || { echo "登录失败"; exit 1; }

# Seed an empty environment for deterministic assertions.
for vm in smoke1 fromimg sharetwo shareclean iso-e2e iso-bad; do VCMD vm delete "$vm" >/dev/null 2>&1 || true; done
for img in $($V --server "$SERVER" --json image list 2>/dev/null | python3 -c 'import sys,json; print(" ".join(i["id"] for i in json.load(sys.stdin).get("images",[]) if i["name"]=="base-test"))' 2>/dev/null); do
  VCMD image delete "$img" >/dev/null 2>&1 || true
done

echo "===== 1. auth & static ====="
code=$(curl -s -o /dev/null -w '%{http_code}' "$API/vms"); [ "$code" = "401" ] && ok "unauth /vms -> 401" || bad "unauth /vms -> $code"
code=$(curl -s -o /dev/null -w '%{http_code}' "$SERVER/"); [ "$code" = "200" ] && ok "web index 200" || bad "web index $code"
code=$(curl -s -o /dev/null -w '%{http_code}' "$SERVER/app.js"); [ "$code" = "200" ] && ok "web app.js 200" || bad "web app.js $code"
code=$(curl -s -o /dev/null -w '%{http_code}' "$SERVER/style.css"); [ "$code" = "200" ] && ok "web style.css 200" || bad "web style.css $code"
code=$(curl -s -o /dev/null -w '%{http_code}' "$SERVER/vnc.js"); [ "$code" = "200" ] && ok "web vnc.js 200" || bad "web vnc.js $code"

echo "===== 2. VM lifecycle ====="
VCMD vm create --name smoke1 --vcpus 1 --memory 256 --disk 1G >"$TMPDIR/create.out" 2>&1 && ok "vm create" || { bad "vm create"; cat "$TMPDIR/create.out"; }
VCMD vm start smoke1 >/dev/null 2>&1 && ok "vm start" || bad "vm start"
sleep 1
VCMD vm get smoke1 --json 2>/dev/null | grep '"state": "running"' >/dev/null && ok "vm running state" || { VCMD vm get smoke1; bad "state not running"; }
VCMD vm screenshot smoke1 -o "$TMPDIR/smoke1.png" >/dev/null 2>&1 && file "$TMPDIR/smoke1.png" | grep 'PNG image data' >/dev/null && ok "screenshot PNG" || bad "screenshot"
VCMD vm console smoke1 --json | grep '"vncUri"' >/dev/null && ok "console info" || bad "console info"
VCMD vm reboot smoke1 >/dev/null 2>&1 && ok "vm reboot" || bad "vm reboot"
sleep 1
VCMD vm force-stop smoke1 >/dev/null 2>&1 && ok "vm force-stop" || bad "vm force-stop"
sleep 1
VCMD vm get smoke1 --json | grep '"state": "stopped"' >/dev/null && ok "vm stopped after force-stop" || bad "state after force-stop"
sleep 1
vnc_inactive=$(python3 "$ROOT/scripts/vnc-ws-test.py" --server "$SERVER" --vm smoke1 --expect-inactive 2>&1 || true)
if printf '%s\n' "$vnc_inactive" | grep '^PASS:' >/dev/null; then ok "VNC: inactive VM WebSocket rejected (409)"; else bad "VNC inactive VM rejection: $vnc_inactive"; fi
VCMD vm start smoke1 >/dev/null 2>&1 && ok "vm restart after stop" || bad "vm restart after stop"
sleep 1
vnc_out=$(python3 "$ROOT/scripts/vnc-ws-test.py" --server "$SERVER" --vm smoke1 2>&1 || true)
if printf '%s\n' "$vnc_out" | grep '^FAIL:' >/dev/null; then bad "VNC WebSocket RFB checks had failures"; fi
vnc_pass=$(printf '%s\n' "$vnc_out" | sed -n 's/^VNC-RESULT pass=\([0-9][0-9]*\) fail=\([0-9][0-9]*\)$/\1/p')
vnc_fail=$(printf '%s\n' "$vnc_out" | sed -n 's/^VNC-RESULT pass=\([0-9][0-9]*\) fail=\([0-9][0-9]*\)$/\2/p')
if [ -n "$vnc_pass" ] && [ "$vnc_fail" = "0" ]; then
  pass=$((pass + vnc_pass))
  ok "VNC WebSocket RFB proxy ($vnc_pass checks)"
else
  bad "VNC WebSocket RFB proxy: $(printf '%s' "$vnc_out" | tail -3)"
fi

echo "===== 3. crash detection ====="
QPID=$(pgrep -f 'guest=smoke1' | head -1 || true)
if [ -n "${QPID:-}" ]; then
  kill -9 "$QPID"
  sleep 4
  st=$(VCMD vm get smoke1 --json | python3 -c 'import sys,json; d=json.load(sys.stdin); print(d["state"], "|", d.get("lastError",""))')
  echo "state after kill -9: $st"
  echo "$st" | grep -Eq '^(crashed|failed|stopped)' >/dev/null && ok "crash state updated" || bad "crash state not updated: $st"
  VCMD system events --json | grep 'crashed\|failed' >/dev/null && ok "crash event recorded" || bad "no crash event"
else
  bad "could not find qemu pid"
fi
VCMD vm force-stop smoke1 >/dev/null 2>&1 || true

echo "===== 3b. VNC open link (native VNC proxy) ====="
VCMD vm start smoke1 >/dev/null 2>&1 && ok "vm start smoke1 for VNC share" || bad "vm start smoke1 for VNC share"
for vm2 in sharetwo shareclean; do
  VCMD vm create --name "$vm2" --vcpus 1 --memory 256 --disk 1G >"$TMPDIR/$vm2.out" 2>&1 && ok "vm create $vm2" || { bad "vm create $vm2"; cat "$TMPDIR/$vm2.out"; }
  VCMD vm start "$vm2" >/dev/null 2>&1 && ok "vm start $vm2" || bad "vm start $vm2"
done
for i in $(seq 1 30); do
  states=$(for n in smoke1 sharetwo shareclean; do VCMD vm get "$n" --json 2>/dev/null | python3 -c 'import sys,json; print(json.load(sys.stdin).get("state",""))' 2>/dev/null; done | tr '\n' ' ')
  [ "$states" = "running running running " ] && break
  sleep 1
done
VNC_SHARE_STATE="$TMPDIR/vnc-share-state.json"
share_out=$(python3 "$ROOT/scripts/vnc-share-test.py" --server "$SERVER" --vm smoke1 --vm2 sharetwo --delete-vm shareclean --state-file "$VNC_SHARE_STATE" 2>&1 || true)
if printf '%s\n' "$share_out" | grep '^FAIL:' >/dev/null; then bad "VNC open link checks had failures: $(printf '%s\n' "$share_out" | grep '^FAIL:' | head -3)"; fi
share_pass=$(printf '%s\n' "$share_out" | sed -n 's/^VNC-SHARE-RESULT pass=\([0-9][0-9]*\) fail=\([0-9][0-9]*\)$/\1/p')
share_fail=$(printf '%s\n' "$share_out" | sed -n 's/^VNC-SHARE-RESULT pass=\([0-9][0-9]*\) fail=\([0-9][0-9]*\)$/\2/p')
if [ -n "$share_pass" ] && [ "$share_fail" = "0" ]; then
  pass=$((pass + share_pass))
  ok "VNC open link proxy ($share_pass checks)"
else
  bad "VNC open link proxy: $(printf '%s' "$share_out" | tail -3)"
fi

echo "===== 3c. online system update (sandbox root) ====="
update_out=$(python3 "$ROOT/scripts/update-test.py" --direct --api --server "$SERVER" --data-dir /var/lib/virtagentos --fetch-bin "$ROOT/artifacts/bin/virtagent-fetch" 2>&1 || true)
if printf '%s\n' "$update_out" | grep '^FAIL:' >/dev/null; then bad "online update checks had failures: $(printf '%s\n' "$update_out" | grep '^FAIL:' | head -3)"; fi
update_pass=$(printf '%s\n' "$update_out" | sed -n 's/^UPDATE-TEST-RESULT pass=\([0-9][0-9]*\) fail=\([0-9][0-9]*\)$/\1/p')
update_fail=$(printf '%s\n' "$update_out" | sed -n 's/^UPDATE-TEST-RESULT pass=\([0-9][0-9]*\) fail=\([0-9][0-9]*\)$/\2/p')
if [ -n "$update_pass" ] && [ "$update_fail" = "0" ]; then
  pass=$((pass + update_pass))
  ok "Online system update script/API ($update_pass checks)"
else
  bad "Online system update: $(printf '%s' "$update_out" | tail -5)"
fi

echo "===== 4. persistence across daemon restart ====="
if systemctl is-active --quiet virtagentd 2>/dev/null; then
  systemctl restart virtagentd; sleep 2
  VCMD vm get smoke1 --json | grep '"name": "smoke1"' >/dev/null && ok "vm persisted after daemon restart" || bad "vm lost after restart"
  restore_out=$(python3 "$ROOT/scripts/vnc-share-test.py" --server "$SERVER" --verify-restored "$VNC_SHARE_STATE" 2>&1 || true)
  restore_pass=$(printf '%s\n' "$restore_out" | sed -n 's/^VNC-SHARE-RESULT pass=\([0-9][0-9]*\) fail=\([0-9][0-9]*\)$/\1/p')
  restore_fail=$(printf '%s\n' "$restore_out" | sed -n 's/^VNC-SHARE-RESULT pass=\([0-9][0-9]*\) fail=\([0-9][0-9]*\)$/\2/p')
  if [ -n "$restore_pass" ] && [ "$restore_fail" = "0" ]; then
    pass=$((pass + restore_pass))
    ok "VNC open link restored after daemon restart ($restore_pass checks)"
  else
    bad "VNC open link restore after daemon restart: $(printf '%s' "$restore_out" | tail -3)"
  fi
  VCMD vm force-stop smoke1 >/dev/null 2>&1 || true
  sleep 1
  stopped_out=$(python3 "$ROOT/scripts/vnc-share-test.py" --server "$SERVER" --verify-restored "$VNC_SHARE_STATE" 2>&1 || true)
  stopped_pass=$(printf '%s\n' "$stopped_out" | sed -n 's/^VNC-SHARE-RESULT pass=\([0-9][0-9]*\) fail=\([0-9][0-9]*\)$/\1/p')
  stopped_fail=$(printf '%s\n' "$stopped_out" | sed -n 's/^VNC-SHARE-RESULT pass=\([0-9][0-9]*\) fail=\([0-9][0-9]*\)$/\2/p')
  if [ -n "$stopped_pass" ] && [ "$stopped_fail" = "0" ]; then
    pass=$((pass + stopped_pass))
    ok "VNC open link stops serving and reports vm-stopped after VM stop ($stopped_pass checks)"
  else
    bad "VNC open link stopped-VM behaviour: $(printf '%s' "$stopped_out" | tail -3)"
  fi
  VCMD vm start smoke1 >/dev/null 2>&1 && ok "vm start after daemon restart" || bad "vm start after restart"
  VCMD vm force-stop smoke1 >/dev/null 2>&1 || true
  VCMD vm force-stop sharetwo >/dev/null 2>&1 || true
else
  echo "SKIP: virtagentd not managed by systemd on this host"
fi

echo "===== 5. images ====="
qemu-img create -f qcow2 "$TMPDIR/base-test.qcow2" 64M >/dev/null
VCMD image import "$TMPDIR/base-test.qcow2" --name base-test --desc "e2e base" >"$TMPDIR/imgimp.out" 2>&1 && ok "image import" || { bad "image import"; cat "$TMPDIR/imgimp.out"; }
IMGID=$(VCMD image list --json | python3 -c 'import sys,json; imgs=json.load(sys.stdin)["images"]; print([i["id"] for i in imgs if i["name"]=="base-test"][0])' 2>/dev/null)
[ -n "$IMGID" ] && ok "image listed ($IMGID)" || bad "image not listed"
[ -n "$IMGID" ] && VCMD image verify "$IMGID" >/dev/null 2>&1 && ok "image verify" || bad "image verify"
VCMD vm create --name fromimg --vcpus 1 --memory 256 --disk 1G --image "$IMGID" >"$TMPDIR/vmimg.out" 2>&1 && ok "vm create from image" || { bad "vm create from image"; cat "$TMPDIR/vmimg.out"; }
VCMD image delete "$IMGID" >/dev/null 2>&1 && bad "image delete should fail while referenced" || ok "image delete blocked by reference"
VCMD image list --json | grep "$IMGID" >/dev/null && ok "image still present" || bad "image disappeared"
VCMD vm delete fromimg >/dev/null 2>&1 && ok "vm delete fromimg" || bad "vm delete fromimg"
VCMD image delete "$IMGID" >/dev/null 2>&1 && ok "image delete after ref removed" || bad "image delete after deref"
VCMD vm delete smoke1 >/dev/null 2>&1 && ok "vm delete smoke1" || bad "vm delete smoke1"
VCMD vm delete sharetwo >/dev/null 2>&1 && ok "vm delete sharetwo" || bad "vm delete sharetwo"
VCMD vm list --json | python3 -c 'import sys,json; assert json.load(sys.stdin).get("vms",[])==[]' 2>/dev/null && ok "vm list empty" || { VCMD vm list; bad "vm list not empty"; }

echo "===== 5b. Web file manager (/data) & VM first boot from ISO ====="
TOKEN=$(curl -s -X POST "$API/auth/login" -H 'Content-Type: application/json' -d "{\"username\":\"$ADMIN_USER\",\"password\":\"$ADMIN_PASS\"}" | python3 -c 'import sys,json; print(json.load(sys.stdin).get("token",""))' 2>/dev/null)
AUTH="Authorization: Bearer $TOKEN"
code=$(curl -s -o /dev/null -w '%{http_code}' "$API/files"); [ "$code" = "401" ] && ok "unauth /files -> 401" || bad "unauth /files -> $code"
curl -s -X DELETE -H "$AUTH" "$API/files?path=e2e-files" >/dev/null 2>&1 || true
curl -s -X DELETE -H "$AUTH" "$API/files?path=e2e-iso" >/dev/null 2>&1 || true
code=$(curl -s -o "$TMPDIR/files-root.json" -w '%{http_code}' -H "$AUTH" "$API/files")
if [ "$code" = "200" ] && python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); assert d["root"].endswith("/data") and d["path"]=="" and d["diskUsage"]["totalBytes"]>0 and 0<=d["diskUsage"]["usagePercent"]<=100' "$TMPDIR/files-root.json" 2>/dev/null; then ok "file list root is /data with disk usage"; else bad "file list root: $(head -c 300 "$TMPDIR/files-root.json")"; fi
code=$(curl -s -o "$TMPDIR/files-usage.json" -w '%{http_code}' -H "$AUTH" "$API/files/usage?path=e2e-files")
if [ "$code" = "404" ] || [ "$code" = "400" ]; then ok "file usage rejects missing path"; else bad "file usage missing path -> $code"; fi
code=$(curl -s -o "$TMPDIR/files-usage.json" -w '%{http_code}' -H "$AUTH" "$API/files/usage")
if [ "$code" = "200" ] && python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); assert d["totalBytes"]>0 and d["usedBytes"]<=d["totalBytes"] and 0<=d["usagePercent"]<=100 and "path" in d' "$TMPDIR/files-usage.json" 2>/dev/null; then ok "file usage endpoint returns disk space usage"; else bad "file usage endpoint: $(head -c 300 "$TMPDIR/files-usage.json")"; fi
code=$(curl -s -o /dev/null -w '%{http_code}' -H "$AUTH" "$API/files/usage?path=../etc")
[ "$code" = "400" ] || [ "$code" = "403" ] && ok "file usage path escape rejected ($code)" || bad "file usage path escape -> $code"
for badp in '../etc/passwd' '%2Fetc%2Fpasswd' '/etc/passwd' 'a/../../etc/passwd'; do
  code=$(curl -s -o /dev/null -w '%{http_code}' -H "$AUTH" "$API/files?path=$badp")
  [ "$code" = "400" ] || [ "$code" = "403" ] && ok "file path escape rejected: $badp ($code)" || bad "file path escape $badp -> $code"
done
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "$AUTH" -H 'Content-Type: application/json' -d '{"path":"e2e-files/sub"}' "$API/files/mkdir")
[ "$code" = "201" ] && ok "file mkdir nested" || bad "file mkdir -> $code"
printf 'virtagent-file-content\n' > "$TMPDIR/e2e-upload.txt"
code=$(curl -s -o "$TMPDIR/e2e-up.json" -w '%{http_code}' -X POST -H "$AUTH" -F "file=@$TMPDIR/e2e-upload.txt;filename=upload.txt" "$API/files/upload?path=e2e-files/sub")
[ "$code" = "201" ] && grep -q 'upload.txt' "$TMPDIR/e2e-up.json" && ok "file upload" || bad "file upload -> $code $(cat "$TMPDIR/e2e-up.json")"
code=$(curl -s -o "$TMPDIR/e2e-dl.txt" -w '%{http_code}' -H "$AUTH" "$API/files/download?path=e2e-files/sub/upload.txt")
[ "$code" = "200" ] && grep -q 'virtagent-file-content' "$TMPDIR/e2e-dl.txt" && ok "file download content" || bad "file download -> $code"
code=$(curl -s -o "$TMPDIR/e2e-list.json" -w '%{http_code}' -H "$AUTH" "$API/files?path=e2e-files/sub")
[ "$code" = "200" ] && grep -q '"name":"upload.txt"' "$TMPDIR/e2e-list.json" && ok "file list subdir" || bad "file list subdir -> $code"
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "$AUTH" -H 'Content-Type: application/json' -d '{"from":"e2e-files/sub/upload.txt","to":"e2e-files/renamed.txt"}' "$API/files/rename")
[ "$code" = "200" ] && ok "file rename" || bad "file rename -> $code"
mkdir -p /tmp/va-e2e-outside && printf 'outside-secret\n' > /tmp/va-e2e-outside/secret.txt
ln -sfn /tmp/va-e2e-outside /data/e2e-files/escape
code=$(curl -s -o /dev/null -w '%{http_code}' -H "$AUTH" "$API/files/download?path=e2e-files/escape/secret.txt")
[ "$code" = "403" ] && ok "file symlink escape forbidden (403)" || bad "file symlink escape -> $code"
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "$AUTH" -F "file=@$TMPDIR/e2e-upload.txt;filename=renamed.txt" "$API/files/upload?path=e2e-files")
[ "$code" = "201" ] && ok "file upload overwrite existing file" || bad "file upload overwrite -> $code"
# upload over a symlink is rejected
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "$AUTH" -F "file=@$TMPDIR/e2e-upload.txt;filename=escape" "$API/files/upload?path=e2e-files")
[ "$code" = "403" ] && ok "file upload over symlink rejected (403)" || bad "file upload over symlink -> $code"
[ "$(cat /tmp/va-e2e-outside/secret.txt)" = "outside-secret" ] && ok "outside /data file untouched" || bad "outside file changed"
code=$(curl -s -o /dev/null -w '%{http_code}' -X DELETE -H "$AUTH" "$API/files?path=")
[ "$code" = "400" ] && ok "file delete /data root rejected" || bad "file delete root -> $code"
code=$(curl -s -o /dev/null -w '%{http_code}' -X DELETE -H "$AUTH" "$API/files?path=e2e-files")
[ "$code" = "200" ] && ok "file delete directory recursively" || bad "file delete dir -> $code"
[ ! -e /data/e2e-files ] && ok "file delete removed directory" || bad "file delete left directory"
rm -rf /tmp/va-e2e-outside
# ISO upload + VM creation with first boot from ISO.
mkdir -p "$TMPDIR/iso-src"; printf 'not-a-bootable-iso' > "$TMPDIR/iso-src/fake.iso"
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "$AUTH" -H 'Content-Type: application/json' -d '{"path":"e2e-iso"}' "$API/files/mkdir")
[ "$code" = "201" ] && ok "ISO staging directory created" || bad "ISO staging mkdir -> $code"
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "$AUTH" -F "file=@$TMPDIR/iso-src/fake.iso;filename=fake.iso" "$API/files/upload?path=e2e-iso")
[ "$code" = "201" ] && ok "ISO uploaded to /data via file manager" || bad "ISO upload -> $code"
curl -s -H "$AUTH" "$API/isos" > "$TMPDIR/isos.json"
grep -q 'e2e-iso/fake.iso' "$TMPDIR/isos.json" && ok "ISO listed by /isos" || bad "ISO listing: $(head -c 200 "$TMPDIR/isos.json")"
VCMD vm create --name iso-e2e --vcpus 1 --memory 256 --disk 1G --iso /data/e2e-iso/fake.iso >"$TMPDIR/iso-create.out" 2>&1 && ok "vm create with ISO" || { bad "vm create with ISO"; cat "$TMPDIR/iso-create.out"; }
if VCMD vm get iso-e2e --json 2>/dev/null | python3 -c 'import sys,json; d=json.load(sys.stdin); assert d.get("isoPath")=="/data/e2e-iso/fake.iso" and d.get("isoFirstBoot") is True' 2>/dev/null; then ok "vm metadata isoPath + isoFirstBoot"; else bad "vm ISO metadata"; fi
if virsh dumpxml iso-e2e 2>/dev/null | python3 -c 'import sys,re; x=sys.stdin.read(); os=re.search(r"<os>.*?</os>",x,re.S).group(0); b=re.findall(r"<boot dev=.([a-z]+).?/>",os); assert b[:2]==["cdrom","hd"], b; assert "device=\x27cdrom\x27" in x and "e2e-iso/fake.iso" in x' 2>/dev/null; then ok "libvirt XML cdrom-first boot + ISO source"; else bad "libvirt ISO XML"; fi
VCMD vm start iso-e2e >/dev/null 2>&1 && ok "vm start with ISO" || bad "vm start with ISO"
sleep 1
if VCMD vm get iso-e2e --json 2>/dev/null | python3 -c 'import sys,json; d=json.load(sys.stdin); assert not d.get("isoFirstBoot", False), d.get("isoFirstBoot")' 2>/dev/null; then ok "isoFirstBoot cleared after first boot"; else bad "isoFirstBoot not cleared"; fi
if virsh dumpxml --inactive iso-e2e 2>/dev/null | python3 -c 'import sys,re; x=sys.stdin.read(); os=re.search(r"<os>.*?</os>",x,re.S).group(0); b=re.findall(r"<boot dev=.([a-z]+).?/>",os); assert b[:2]==["hd","cdrom"], b' 2>/dev/null; then ok "persistent boot order switches to disk-first after first ISO boot"; else bad "boot order not switched"; fi
VCMD vm eject-iso iso-e2e >/dev/null 2>&1 && ok "vm eject-iso" || bad "vm eject-iso"
if VCMD vm get iso-e2e --json 2>/dev/null | python3 -c 'import sys,json; d=json.load(sys.stdin); assert not d.get("isoPath")' 2>/dev/null && ! virsh dumpxml --inactive iso-e2e 2>/dev/null | grep -q "device='cdrom'"; then ok "ISO ejected from metadata and libvirt XML"; else bad "ISO eject state"; fi
VCMD vm force-stop iso-e2e >/dev/null 2>&1 || true
VCMD vm delete iso-e2e >/dev/null 2>&1 || true
curl -s -X DELETE -H "$AUTH" "$API/files?path=e2e-iso" >/dev/null 2>&1 || true
out=$(VCMD vm create --name iso-bad --disk 1G --iso /etc/passwd 2>&1 || true)
printf '%s' "$out" | grep -q 'ISO 镜像无效' && ok "vm create rejects ISO outside /data" || bad "vm create ISO outside /data: $out"
VCMD vm delete iso-bad >/dev/null 2>&1 || true

echo "===== 6. networks / tasks / events / audit ====="
VCMD network list --json | grep 'va-br0' >/dev/null && ok "network list has va-br0" || bad "network list"
VCMD network create --name va-br1 --cidr 192.168.201.1/24 >/dev/null 2>&1 && ok "network create" || bad "network create"
VCMD network delete va-br1 >/dev/null 2>&1 && ok "network delete" || bad "network delete"
code=$(curl -s -o "$TMPDIR/pci.json" -w '%{http_code}' -H "$AUTH" "$API/pci")
if [ "$code" = "200" ] && python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); assert isinstance(d.get("devices"),list) and "iommuEnabled" in d and "vfioAvailable" in d' "$TMPDIR/pci.json" 2>/dev/null; then ok "PCI passthrough device list API"; else bad "PCI list API: $(head -c 300 "$TMPDIR/pci.json")"; fi
code=$(curl -s -o /dev/null -w '%{http_code}' "$API/pci"); [ "$code" = "401" ] && ok "unauth /pci -> 401" || bad "unauth /pci -> $code"
out=$(VCMD vm create --name pci-bad --disk 1G --pci bogus 2>&1 || true)
printf '%s' "$out" | grep -q '无效 PCI 设备地址\|不存在或不可直通' && ok "vm create rejects invalid PCI address" || bad "vm create invalid PCI address: $out"
VCMD task list --json | grep 'vm.create' >/dev/null && ok "task list" || bad "task list"
VCMD system events --json | grep 'vm.created' >/dev/null && ok "events list" || bad "events list"
VCMD system audit --json | grep 'vm.create' >/dev/null && ok "audit list" || bad "audit list"
VCMD system health --json | grep 'libvirt' >/dev/null && ok "health json" || bad "health json"

echo "===== 7. error handling ====="
VCMD vm get no-such-vm >/dev/null 2>&1 && bad "get missing vm should fail" || ok "missing vm returns error"
missing_out=$(VCMD vm start no-such-vm 2>&1 || true)
printf '%s' "$missing_out" | grep '不存在' >/dev/null && ok "missing vm error message" || bad "missing vm error message"
VCMD vm create --name bad/name >/dev/null 2>&1 && bad "invalid vm name should fail" || ok "invalid vm name rejected"

echo "===== RESULT: pass=$pass fail=$fail ====="
exit $([ $fail -eq 0 ] && echo 0 || echo 1)
