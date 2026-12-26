#!/usr/bin/env python3
"""Mark the FAT EFI boot partition in a hybrid ISO GPT as EFI System Partition.

isohybrid -u creates a hybrid MBR + GPT table, but it marks the EFI FAT image
partition as Microsoft Basic Data (GPT type a2a0d0eb-...). Strict UEFI firmware
booting the ISO from USB/disk expects the GPT EFI System Partition type
(C12A7328-F81F-11D2-BA4B-00A0C93EC93B). This helper patches both the primary and
backup GPT entries/headers (with CRC32 recalculation) and leaves the MBR hybrid
layout (BIOS boot partition + MBR type 0xef) intact.

Usage: patch-gpt-esp.py <iso-file> [efi-image-size-bytes]
"""
import struct
import sys
import uuid
import zlib

EFI_SYSTEM_GUID = uuid.UUID("C12A7328-F81F-11D2-BA4B-00A0C93EC93B").bytes_le
BASIC_DATA_GUID = uuid.UUID("EBD0A0A2-B9E5-4433-87C0-68B6B72699C7").bytes_le
SECTOR = 512


def crc32(data):
    return zlib.crc32(data) & 0xFFFFFFFF


def find_esp_entry(entries, count, size, hint_bytes):
    hint_sectors = hint_bytes // SECTOR if hint_bytes else 0
    candidates = []
    for i in range(count):
        e = entries[i * size:(i + 1) * size]
        if len(e) < 56:
            continue
        tguid = bytes(e[0:16])
        if tguid == b"\x00" * 16:
            continue
        first_lba, last_lba = struct.unpack_from("<QQ", e, 32)
        if first_lba == 0:
            continue  # ISO filesystem partition starts at LBA 0
        sectors = last_lba - first_lba + 1
        is_basic = (tguid == BASIC_DATA_GUID) or (tguid == EFI_SYSTEM_GUID)
        if not is_basic:
            continue
        if hint_sectors and sectors == hint_sectors:
            return i
        candidates.append((i, first_lba, sectors))
    if not candidates:
        raise SystemExit("patch-gpt-esp: no non-zero-start data partition found in GPT")
    # Choose the partition with the largest start sector (the appended EFI image).
    candidates.sort(key=lambda x: x[1])
    return candidates[-1][0]


def patch_entries(entries, count, size, idx, hint_bytes):
    off = idx * size
    e = bytearray(entries[off:off + size])
    first_lba, last_lba = struct.unpack_from("<QQ", e, 32)
    name = "EFI System Partition".encode("utf-16-le")[:72].ljust(72, b"\x00")
    e[0:16] = EFI_SYSTEM_GUID
    e[56:56 + 72] = name[:72]
    entries[off:off + size] = e
    return first_lba, last_lba - first_lba + 1


def patch_header(header):
    h = bytearray(header)
    hsize = struct.unpack_from("<I", h, 12)[0]
    if hsize < 92 or hsize > len(h):
        raise SystemExit("patch-gpt-esp: invalid GPT header size")
    struct.pack_into("<I", h, 16, 0)
    struct.pack_into("<I", h, 16, crc32(bytes(h[:hsize])))
    return bytes(h)


def patch_gpt(path, hint_bytes):
    with open(path, "r+b") as f:
        f.seek(1 * SECTOR)
        ph = f.read(SECTOR)
        if len(ph) != SECTOR or ph[:8] != b"EFI PART":
            raise SystemExit("patch-gpt-esp: primary GPT header not found")
        hsize = struct.unpack_from("<I", ph, 12)[0]
        backup_lba = struct.unpack_from("<Q", ph, 32)[0]
        ent_lba = struct.unpack_from("<Q", ph, 72)[0]
        count = struct.unpack_from("<I", ph, 80)[0]
        esz = struct.unpack_from("<I", ph, 84)[0]
        if count == 0 or esz < 128 or esz > 4096:
            raise SystemExit("patch-gpt-esp: invalid GPT entry array geometry")
        f.seek(ent_lba * SECTOR)
        pentries = bytearray(f.read(count * esz))
        idx = find_esp_entry(pentries, count, esz, hint_bytes)
        first_lba, sectors = patch_entries(pentries, count, esz, idx, hint_bytes)
        new_crc = crc32(bytes(pentries))
        # write primary entries
        f.seek(ent_lba * SECTOR)
        f.write(pentries)
        ph = bytearray(ph)
        struct.pack_into("<I", ph, 88, new_crc)
        ph = bytearray(patch_header(ph))
        f.seek(1 * SECTOR)
        f.write(ph)

        # patch backup GPT header + entries if present
        if backup_lba > 1:
            f.seek(backup_lba * SECTOR)
            bh = f.read(SECTOR)
            if len(bh) == SECTOR and bh[:8] == b"EFI PART":
                bh = bytearray(bh)
                b_ent_lba = struct.unpack_from("<Q", bh, 72)[0]
                b_count = struct.unpack_from("<I", bh, 80)[0]
                b_esz = struct.unpack_from("<I", bh, 84)[0]
                if b_count == count and b_esz == esz:
                    f.seek(b_ent_lba * SECTOR)
                    f.write(pentries)
                    struct.pack_into("<I", bh, 88, new_crc)
                    bh = bytearray(patch_header(bh))
                    f.seek(backup_lba * SECTOR)
                    f.write(bh)
    print("patch-gpt-esp: GPT entry %d marked EFI System Partition (LBA %d, %d sectors, guid %s)" %
          (idx, first_lba, sectors, uuid.UUID(bytes_le=EFI_SYSTEM_GUID)))


def main():
    if len(sys.argv) < 2:
        raise SystemExit(__doc__)
    hint = int(sys.argv[2]) if len(sys.argv) > 2 and sys.argv[2] else 0
    patch_gpt(sys.argv[1], hint)


if __name__ == "__main__":
    main()
