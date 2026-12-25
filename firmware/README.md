# mat firmware

The Car Thing side of [Music Assistant Thing](../README.md): Void Linux armv7l
with runit, BlueZ, Weston and Chromium in kiosk mode, plus the `carthing-ma`
daemon in `app/` (BLE peripheral and the on-screen UI).

Prebuilt zips are on the [Releases](https://github.com/Infinitte/carthing-mat/releases)
page. To build one yourself you need Docker and [`just`](https://github.com/casey/just):

```
cd firmware
just docker-qemu   # once, on non-arm hosts
just docker-run
```

The flashable zip lands in `firmware/output/carthing_ma_firmware_<version>.zip`.
