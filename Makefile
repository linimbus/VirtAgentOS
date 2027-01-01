.PHONY: help host-setup build-go dev-deploy verify debian-iso debian-test debian-disk debian-disk-test debian-install-test debian-wizard-test debian-wifi-iso debian-wifi-test debian-wifi-disk debian-wifi-disk-test debian-wifi-install-test clean-dev

ROOT := $(abspath $(dir $(lastword $(MAKEFILE_LIST))))
GO ?= /usr/local/go/bin/go
VERSION := $(shell cat $(ROOT)/VERSION 2>/dev/null || echo 0.1.0)
STD_ISO := $(ROOT)/artifacts/debian/virtagentos-debian-$(VERSION)-amd64.iso
STD_QCOW := $(ROOT)/artifacts/debian/virtagentos-debian-$(VERSION)-amd64.qcow2
WIFI_ISO := $(ROOT)/artifacts/debian-wifi/virtagentos-debian-$(VERSION)-amd64-wifi.iso
WIFI_QCOW := $(ROOT)/artifacts/debian-wifi/virtagentos-debian-$(VERSION)-amd64-wifi.qcow2
LDFLAGS := -s -w -X virtagentos/internal/model.Version=$(VERSION)
GOENV := PATH=/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin GOPROXY=https://goproxy.cn,direct GOSUMDB=sum.golang.google.cn

help:
	@echo "VirtAgentOS targets:"
	@echo "  make host-setup   - install WSL/Ubuntu host dependencies (root)"
	@echo "  make build-go     - build static virtagentd + virtagent binaries"
	@echo "  make dev-deploy   - deploy virtagentd on WSL host (systemd)"
	@echo "  make verify       - run end-to-end verification against running daemon"
	@echo "  make debian-iso   - Debian 13.8 (Trixie) amd64 minimal live ISO build (standard, no WiFi)"
	@echo "  make debian-test  - boot standard Debian ISO in QEMU (BIOS + UEFI) and verify services/apt"
	@echo "  make debian-disk  - build standard persistent Debian 13 qcow2 disk image (BIOS + UEFI, apt persists)"
	@echo "  make debian-disk-test - verify standard persistent Debian disk (boot, apt, persistence across reboot)"
	@echo "  make debian-install-test - install standard Debian ISO with custom partitions/filesystems/NICs and boot"
	@echo "  make debian-wizard-test - drive interactive installer wizard on standard live ISO and boot installed disk"
	@echo "  make debian-wifi-iso  - build separate WiFi release ISO (mainstream WiFi firmware/tools)"
	@echo "  make debian-wifi-test - boot WiFi release ISO in QEMU (BIOS + UEFI) and verify WiFi stack"
	@echo "  make debian-wifi-disk - build separate WiFi release persistent qcow2 disk image"
	@echo "  make debian-wifi-disk-test - verify WiFi release qcow2 (boot, apt, WiFi, persistence)"
	@echo "  make debian-wifi-install-test - install WiFi release ISO and boot installed disk"
	@echo "  make clean-dev    - remove dev runtime data and test VMs"

host-setup:
	bash $(ROOT)/scripts/setup-host.sh

build-go:
	mkdir -p $(ROOT)/artifacts/bin
	cd $(ROOT)/backend && $(GOENV) CGO_ENABLED=0 $(GO) build -mod=vendor -trimpath -ldflags "$(LDFLAGS)" -o $(ROOT)/artifacts/bin/virtagentd ./cmd/virtagentd
	cd $(ROOT)/backend && $(GOENV) CGO_ENABLED=0 $(GO) build -mod=vendor -trimpath -ldflags "$(LDFLAGS)" -o $(ROOT)/artifacts/bin/virtagent ./cmd/virtagent
	cd $(ROOT)/backend && $(GOENV) CGO_ENABLED=0 $(GO) build -mod=vendor -trimpath -ldflags "$(LDFLAGS)" -o $(ROOT)/artifacts/bin/virtagent-fetch ./cmd/virtagent-fetch

dev-deploy: build-go
	bash $(ROOT)/scripts/dev-deploy.sh

verify:
	bash $(ROOT)/scripts/verify-e2e.sh

debian-iso:
	bash $(ROOT)/scripts/debian-build.sh

debian-test:
	python3 $(ROOT)/scripts/debian-iso-test.py --iso $(STD_ISO)

debian-disk:
	bash $(ROOT)/scripts/debian-build-disk.sh

debian-disk-test:
	python3 $(ROOT)/scripts/debian-disk-test.py --image $(STD_QCOW)

debian-install-test:
	python3 $(ROOT)/scripts/install-test.py --iso $(STD_ISO) --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic

debian-wizard-test:
	python3 $(ROOT)/scripts/install-wizard-test.py --iso $(STD_ISO)

debian-wifi-iso:
	bash $(ROOT)/scripts/debian-build.sh --wifi

debian-wifi-test:
	python3 $(ROOT)/scripts/debian-iso-test.py --wifi --iso $(WIFI_ISO)

debian-wifi-disk:
	bash $(ROOT)/scripts/debian-build-disk.sh --wifi

debian-wifi-disk-test:
	python3 $(ROOT)/scripts/debian-disk-test.py --wifi --image $(WIFI_QCOW)

debian-wifi-install-test:
	python3 $(ROOT)/scripts/install-test.py --wifi --iso $(WIFI_ISO) --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic

clean-dev:
	-systemctl stop virtagentd 2>/dev/null || true
	-rm -rf /var/lib/virtagentos/vms/* /var/lib/virtagentos/disks/* /var/lib/virtagentos/images/* \
		/var/lib/virtagentos/tasks/* /var/lib/virtagentos/serial/* /var/lib/virtagentos/tap-bridge/* \
		/var/lib/virtagentos/tmp/* /var/lib/virtagentos/secrets/* /var/lib/virtagentos/vnc-tls/* \
		/var/lib/virtagentos/monitor.db /var/lib/virtagentos/monitor.db-wal /var/lib/virtagentos/monitor.db-shm \
		/var/lib/virtagentos/schedules.json /var/lib/virtagentos/schedule-runs/*
	@echo "runtime data cleaned; auth/config kept"
