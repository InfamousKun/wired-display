# Troubleshooting

The PC window names the problem and the next step. **Show log** has the details. The log is also at `C:\Program Files\Relay Display\wired-display.log`.

## Installing the iPad app

### Sideloadly: device error 13.0

You see `Install failed: device error 13.0`. The Sideloadly log may also say `Could not get device name&class: device error 13.0` near the top. Pressing **Re-Pair** may show `Could not connect to lockdown: Invalid HostID (-21)`.

**Cause.** In the case we solved, the app and its signature were fine. The PC held an old pairing file for the iPad, and Windows did not let the new one replace it. Tapping **Trust** worked on the iPad, but the PC kept using the old file.

**Fix**

1. Close iTunes. In File Explorer, turn on **View > Show > Hidden items** and open `C:\ProgramData\Apple\Lockdown`.
2. Find the `.plist` file named after your iPad's ID. Sideloadly shows the ID in its device list. A newer file with the same name ending in `.plist.tmp` confirms this problem.
3. Delete only that iPad's `.plist` file. The others belong to your other devices.
4. Unlock the iPad. In Sideloadly, click the broken-link button, **Re-Pair**, and tap **Trust** on the iPad.
5. When it says `Pairing repaired`, click **Start** again.

### The app closes at once or won't open

Trust your Apple ID in **Settings > General > VPN & Device Management**, then turn on **Developer Mode** in **Settings > Privacy & Security**. With a free Apple ID, the app stops opening after 7 days. Install it again with Sideloadly.

## Connecting

| The PC window says | What to do |
|---|---|
| Apple's USB driver isn't running | Install [iTunes from Apple](https://www.apple.com/itunes/download/win64), not the Microsoft Store version, then plug the iPad back in |
| Plug in your iPad | Try another cable or port. Charge-only cables don't work |
| iPad found | Unlock the iPad and open Relay Display on it |
| iPad found, but it isn't answering | Tap **Trust** on the iPad, or repair the pairing as described above |

### It works by cable but not over Wi-Fi

- Connect the cable once with this version on both devices. That is what pairs them.
- On the iPad, turn on **Settings > Privacy & Security > Local Network > Relay Display**.
- Put both devices on the same network. Guest networks, and routers with "client" or "AP isolation", keep devices apart.
- Turn off any VPN on the iPad or PC and try again.
- Keep Relay Display open on the iPad. iPadOS closes the connection when the app is in the background.

## Picture

### Windows doesn't offer this size on the new monitor

Quit Relay Display and open it again, so that the driver reloads its list of sizes. If it still fails, attach the log to a [bug report](https://github.com/InfamousKun/IPad-as-second-monitor/issues/new?template=bug_report.yml). It lists the sizes that Windows offered.

### "Screen updates now" is far below 120

That is normal on a still screen. Only changes are sent, so the number rises when something moves.

### It isn't smooth

- Check that the PC window shows 120 Hz. iPads without ProMotion run at 60 Hz.
- Plug the cable straight into the PC, not through a hub.
- Update your graphics driver.
- A game that uses the whole graphics card also slows the encoder. Limit its frame rate.

### Wi-Fi isn't smooth

Wi-Fi shares the air with everything nearby, so it can't match the cable at every moment. In order of effect:

1. Connect the PC to the router with a network cable, or turn on **Mobile hotspot** in Windows on the 5 GHz band and join it from the iPad. Otherwise every frame crosses the air twice.
2. Use 5 GHz or 6 GHz, close to the router.
3. Turn off AirDrop on the iPad while you use it. It makes the iPad leave the channel for short moments.
4. Search the log for `Wi-Fi carries`. Under about 100 Mb/s, the picture gets a lower bitrate and fast motion looks softer.

### Text is too small

Open **Windows Settings > System > Display**, choose the iPad's monitor and raise **Scale**. 150% to 200% suits most iPads.

## Touch

Touch acts on the wrong screen: open **Tablet PC Settings** in Windows and check which display is set up for touch. Then send a [bug report](https://github.com/InfamousKun/IPad-as-second-monitor/issues/new?template=bug_report.yml) with your monitor layout.
