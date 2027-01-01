# Using FlitKin on a computer

[简体中文](../zh-CN/desktop.md)

[Installation](installation.md) · [Windows](windows.md) · [Linux](linux.md) · [Command line](cli.md) · [Troubleshooting](troubleshooting.md)

## Pair a device

1. On first launch, open **Nearby devices** on both devices and click **Start discovery** on the computer. Alternatively, choose **QR / pairing code** and scan with your phone. After skipping the guide, open **Devices → Add device** to show a QR code or enter an address, port and pairing code manually. Type the six digits together or with the space shown on the screen. Keep any leading zeros.
2. Compare the new six-digit verification code on both screens. Cancel if the codes differ. Each side chooses its own trust level.
3. Choose **Temporary device** for occasional transfers. The pairing lasts 24 hours, works on the LAN and requires approval for each incoming batch within 60 seconds. Devices marked **Trusted device** stay paired and you receive their files automatically.

To invite an Android phone, leave **Nearby devices** open on the phone. Once the phone finds this computer and connects over the LAN, match its temporary **Phone · XXXXXX** ID and click **Invite to pair**. **Invited** means the phone received the request. Enter the computer’s pairing code on the phone, then compare the new verification codes on both screens.

Once **Copy pairing details** succeeds, you can leave the QR page. **Devices** shows the time remaining and a **Cancel invite** button. Choose **Add device** to reopen the same invitation. It lasts up to two minutes from creation. Copying doesn't restart the timer. Both devices still need to confirm the verification code when the other device connects.

If you only copy individual fields or copying fails, leaving the QR page ends the invitation. Refreshing, switching addresses or pairing methods, or closing the app window also ends the current invitation.

If you removed the pairing on only one computer, open **Nearby devices** on both computers and start pairing from **the computer where you removed the pairing**. You can keep the record on the other computer. Compare the new verification code and confirm on both computers.

When you start **Nearby devices** in the desktop app, FlitKin looks for invitations over both LAN and Bluetooth. Nearby devices can read your temporary ID and LAN address. Switching to settings or another app keeps the same code and the original two-minute deadline. Use **Stop discovery** or close the window to end discovery early. If a network change invalidates the address, restart discovery. Both computers still need to reach each other over the LAN for pairing.

In **Devices**, click the **Reconnect** icon on the right of an offline device’s card to retry now. To review or change its connection settings, right-click the card and choose **Connection**. Both actions keep the selected recipient. If another transfer is blocking the retry, wait for it to finish and try again. You can also open **Connection** from the current device’s header.

Open **Connections** (the network icon beside **Nearby devices**) for an overview of this computer’s paired devices. Each branch shows the LAN and Tailscale routes to one device, including active transfers. It doesn’t scan the network or show links between other devices. Select a device to open **Connection** without changing the recipient. Press Esc to go back.

The overview and the two-route diagram show the time of the last test. For five minutes, they also show the LAN test duration or Tailscale round-trip time and path, when available. These measurements don’t mean a connection is still open. Use **Connection diagnostics** to review details or test again.

Change trust under **Connection**. Switching to temporary disconnects active sessions and revokes remote access, folder grants and clipboard permissions. Editing a device’s name, icon or color affects this computer only.

## Notifications and Bluetooth

After the first pairing on macOS, Windows or a [Linux desktop with notifications](linux.md#desktop-notifications), choose **Allow notifications** or **Set up later** if you haven’t enabled notifications yet. Skipping this step does not affect transfers. The CLI and background service do not request notification access.

Open **Settings → Incoming files** to check system access, send a test or change notification settings. **Transfer and pairing requests** controls both temporary device transfers and Tailscale pairing prompts. You can mute receipt summaries separately. The pop-up card in the window has its own switch. Muting an alert never approves a transfer. A test sends no files. Focus or Do Not Disturb can hide banners even when notifications are allowed.

FlitKin stores notification settings in [`ui-prefs.json`](architecture.md#private-state) in your configuration directory. If it cannot read those settings, it mutes alerts. The app leaves unreadable preferences untouched. Close the window, back up the file and restore a valid copy or fix its permissions. Reopen the window and check your notification settings.

On macOS and Windows, FlitKin skips routine arrival banners while its window is in front. Tailscale pairing alerts can show the peer and code on those systems. Linux keeps both in the window. Always compare the code on both devices before confirming.

On macOS, clicking a single-file notification rechecks the file, then opens it or reveals it in Finder. Some items also offer **Copy**. Windows opens FlitKin. Linux can open FlitKin when the desktop supports notification actions. It listens for clicks for up to a minute on ordinary alerts or until the request expires, with up to eight active listeners. If an old alert no longer responds, use **Transfer history** or check pending requests in the window.

On macOS, if you have a paired phone that can reconnect over the LAN and haven’t yet allowed or denied Bluetooth access, FlitKin asks for permission while the **Devices** page is in the foreground. You don’t need to open **Nearby devices**. Granting access doesn’t start a pairing scan or broadcast a pairing invitation. The background service never prompts for access.

You can also choose **Allow Bluetooth** under **Settings → Incoming files** or grant access when you first start nearby discovery. If you previously declined, open **System Settings → Privacy & Security → Bluetooth** and enable FlitKin. If access is allowed but Bluetooth is off, turn on the radio instead. Return to FlitKin to refresh the status. LAN discovery and QR pairing still work without Bluetooth.

## Send and receive

- **Review first:** Select a device, drop files in the file area, review the queue and click Send. Each device has its own draft.
- **Send to several devices:** With files queued, click **Send to…**. Review the files and check each online recipient by name and device ID, including the current device if you want it to receive a copy. Check the device count on the send button before clicking it. FlitKin sends in list order without changing any device’s draft.
- **Skip** stops sending to the current device and moves on to the next. **Stop all** cancels the remaining sends. Check each device’s confirmed count. Before clicking **Done**, use **Retry** on one device to send only its remaining files. If a receipt is missing, check the destination folder first. Changed files must be selected again. After **Done**, sending the original draft starts a new transfer of all its files.
- **Send immediately:** Drop regular files on an online device card with an empty file queue. The highlighted card receives the files, even if another device was selected. Check the name before releasing. For duplicate names, check the device ID too.
- Drops containing folders, drops on a device with queued files and drops on an offline device only add to the queue. Folders become ZIP archives. Hidden items are skipped by default and symbolic links are always skipped. Check for private files before including hidden items.
- If a device is offline, open FlitKin there and click Send after it reconnects. Drafts are not sent automatically. If a submitted task is already waiting for the device to reconnect, check its status before sending again.
- Paste a screenshot with ⌘V or Ctrl+V, or send text as a UTF-8 file. A single file can be up to 64 GiB.
- Check the incoming card for the sender, names and sizes. Open the saved file or reveal it in the file manager. If a temporary device’s request expires, ask the sender to try again. If your choice was not confirmed, check whether the request is still open and review **Transfer history**.
- If a batch stops after some deliveries, the queue shows how many were confirmed. Only the remaining files stay queued. Check the receiver’s folder before resending any marked **Unconfirmed**.
- Check the device’s queue for file errors and the line below the editor for text and screenshot results. Open **Connection** for recovery steps. A warning on **Transfer history** means some records could not be saved and may be lost when you quit.
- Use **Transfer history** to check individual files, reveal saved items and retry unfinished sends. Removing a record leaves the file on disk. A missing receipt can mean the receiver saved the file. Verify before retrying.

Interrupted transfers of files at least 8 MiB in size may resume. For inbox transfers, resuming requires the receiver to trust the sender. Transfers from temporary devices can be accepted but must restart from the beginning after an interruption. Resume data can expire or be evicted. Keep the source unchanged and leave enough space for the full file.

## Find and forward files in Transfer history

Press ⌘F or Ctrl+F to search file names within the current device, direction or batch. Search ignores case and includes records beyond the first page. Press Esc in the search field to clear it.

Choose **More actions → Send to…** on a received or sent file, or use **Select** to choose several records and then **Send to…**. Choose a paired device with an empty file queue. Review the files in **Devices** and click **Send** when ready. Nothing is sent automatically. To retry a send to its original recipient, use the separate retry action and check for an earlier delivery first.

If any selected file is temporary, missing or has changed, nothing is added. Supported local photos and videos show thumbnails while visible. If a preview is unavailable, the list shows a file icon. **Show thumbnails** in **Settings → Lists and controls → Shared media** applies here too.

## Local folders and search

**Files** opens **All locations**. Your local folders appear first, followed by shared folders grouped by trusted device. Click a folder to open it. Choose **Local files** or a device to see just that location. In a narrow window, use the location menu to switch devices or return to **All locations**.

Choose **Add local folder** to bookmark a folder on this computer. You don’t need a paired device. Select a subfolder outside FlitKin’s settings. Click a folder to browse it or a file to reveal it in the file manager. Removing a folder forgets its bookmark and index, not its files.

Adding a folder here grants no access and doesn’t revoke existing shares. The folder list flags overlaps with known shares. Review **Manage all shares** to change who can see them.

Press **⌘K / Ctrl+K** to open search in **All locations**. By default, it searches bookmarked local folders, transfer history and readable shares on online trusted devices. Searching shares can transfer directory listings over the network. FlitKin matches names on this computer. Upload-only shares are excluded.

Open **Search scope** to choose one or more sources. To search just one device, uncheck **All locations**, then check that device. Editing or clearing the query, refreshing and temporary disconnections keep your selection. Choose **All locations** in the menu to include all available sources again. Switching locations in the sidebar resets the scope.

Press **⌘F / Ctrl+F** to search the current location. **Local files** searches only bookmarked folders. On a device, search covers its readable shares. Inside a folder, search covers that folder and its subfolders. Press **Esc** to leave search. After opening a result, **Back** retraces the subfolders you entered, then returns to the search. Use **↑** to go to the parent folder instead. Moving up or choosing an ancestor in the path keeps your search available.

Results are grouped by source. You can use completed groups while others are loading, or retry a failed device separately. Click a result or press Enter to open a folder, preview a supported photo or PDF, or play a video. For supported local files, FlitKin uses the default app. Other files are highlighted in their folder. Click the path or **Locate** to show a result in its folder instead. FlitKin rechecks access before opening a remote match. The local name index stays in memory and skips hidden entries and symbolic links. Use **Refresh** after changes. If a folder has been replaced, remove its bookmark and select it again.

## Share a folder

Both devices must trust each other. In **All locations**, click **Share with this device** next to the intended recipient. Select a dedicated subfolder, verify the device, choose a name and grant access for 10 minutes, one hour, 24 hours or indefinitely. Each direction requires a separate grant. Start with read-only access on the LAN. New shares default to one hour. In **Manage all shares**, choose **Manage → Duration** to shorten or extend access, or choose **Permanent**. The new duration runs from when you save. Other edits keep the original expiry. Once access expires, share the folder again. For a Tailscale-only device, explicitly allow Tailscale before confirming.

| Permission | What the other device can do |
| --- | --- |
| Read only | Browse, search, preview and download existing and newly added files. |
| Allow additions | Also create folders and upload new files. Existing files are preserved. |
| Upload only | Drop files in the root of the share without listing or downloading its contents. |

Avoid overlapping grants. Pause or revoke a grant to stop access. Copies already downloaded remain on the other device. Review remote access separately for each folder. **Manage all shares** refreshes every five seconds while open. Changes made in the CLI also update the open editor. Revoking a share closes its editor.

Open a shared folder you have permission to read. Press ⌘F or Ctrl+F to search by name. You can also use your favorites in the CLI. Downloading a folder creates a separate copy in your inbox and preserves its directory structure. If the owner revokes access and later shares the folder again, create a new favorite.

## Preview photos and play videos

Open a readable folder on a trusted computer or Android device. Switch between **List view** and **Grid view** at the top of the folder. Thumbnails load as you scroll. Turn off **Show thumbnails** under **Settings → Lists and controls → Shared media** to skip automatic previews.

The sharing device generates video covers. macOS and Linux can supply them when decoding is available. A Windows computer can display covers from another device and play supported videos, but supplies a video icon for its own shared videos. You can still try playback when a cover is missing.

List view shows the name, type and size in separate columns. In a narrow pane, the type and size appear below the file name. Hover over the type or size to see the modification time when available.

- Click a photo cover to open the viewer. Use ← and → or the filmstrip to browse photos and videos on this page. Click a photo or press Space to zoom in, drag to pan and click again to fit. FlitKin requests a sharper preview on demand. **Open in default app** and PDF previews are limited to 16 MiB.
- In a folder, click a video cover or filename to play it directly. Clicking a video in search or favorites does the same. If you reach a video while browsing photos, click the center of the cover or choose **Play here**. Press Space to pause or resume, ← or → to skip ten seconds, M to mute and F for full screen. Drag the timeline to seek. In full screen, move the pointer to bring back the controls. Esc leaves full screen, then closes the viewer.
- Direct playback and **Play** use your video player preference. **Choose automatically** tries an installed player first, then FlitKin if none is found. Select **Open with…** in the viewer or change **Video player** under **Shared media**. On macOS, in-window playback uses AVFoundation. Try IINA, VLC or mpv if a format is unsupported. See also [Windows](windows.md) and [Linux](linux.md).

Playback reads the requested parts of the original video without transcoding. Choose **Download** separately to save a verified copy. One stream can run at a time. Closing the window ends in-window playback. An external player can keep reading while the background service runs. Reopen FlitKin to check the source and route or choose **Stop stream**. The rate shown measures data delivered to the player.

Only use a trusted player. Other local processes with its temporary link can read the video while the stream is active. The player may keep the link in its history. A stream expires if no data is delivered within a minute of starting, or after five minutes without further reads. Stopping the stream or revoking the share cannot recall data already buffered by the player.

## Clipboard

A manual write sends one item to the computer’s clipboard. Background sync shares new copies automatically. Each requires separate permission. On [Linux (Wayland)](linux.md#clipboard-sync), the daemon must run in your graphical session. The sync controls appear only if the compositor supports background clipboard access. A manual write accepts up to 1 MiB of UTF-8 text or 32 MiB of image input. Image decoding also limits each side to 16,384 pixels and the whole image to 40 million pixels. With only `wl-copy`, Wayland supports manual writes. Background sync needs a compatible compositor and is unavailable on X11 and in headless sessions.

On macOS, Windows or Linux (Wayland), open **Connection** for a trusted device. **Clipboard sync** summarizes the current permissions. Expand it and check **Text**, **Images** or both separately for background sharing and receiving. Background sharing applies only to new copies. Shared copies are available for up to 10 minutes. Clipboard sync accepts up to 5 MiB per copy. Send larger items as files.

Automatic sharing skips file selections and some sensitive or temporary copies. macOS respects concealed, transient and generated markers. On macOS 15.4 and later it also skips automatic reads when access requires a prompt or is denied. Windows honors exclusions from monitoring, clipboard history and cloud upload. Wayland checks password-manager and file-transfer markers. An excluded copy can be skipped silently.

To send only on demand, enable direct sending and leave background sharing off. Select the recipient on **Devices** and choose **Send copy** (⌘⇧J or Ctrl+Shift+J). **Copy request delivered** means the other device received the request. The recipient must confirm within five minutes to copy the content. Sending a request cannot retract copies already shared in the background.

Next to **Copy new**, check whether the copy is direct or shared, its type, size and remaining time. Choose **Copy new** to accept it or **Pull** to request the latest shared copy from that device. Both replace the local clipboard. If the copy expires during transfer or image processing, the desktop leaves your clipboard unchanged.

Choose **×** (**Ignore**) to dismiss the current prompt on this computer and keep your clipboard unchanged. You can still pull a shared copy while it is available. If you ignore a direct request, ask the sender to send it again.

If the same device offers a direct copy and a shared copy for confirmation, the direct request takes priority. Once you accept or ignore the request, or it expires or becomes unavailable, the latest valid shared copy appears for separate confirmation. Waiting does not extend either time limit. Automatic copying can still run while a direct request awaits your confirmation. Once you confirm, new shared text received during the transfer requires a separate click to confirm.

Select **Text** under **Receive** to see **Auto-copy short text**. Clearing **Text** pauses auto-copy. If it was on, selecting **Text** again resumes it. Auto-copy replaces the local clipboard. Enable it only for trusted sources. It applies to shared text under 64 KiB and less than 2 minutes old. Images, direct requests and copies recovered after reconnection require confirmation. Expiration does not erase copies already in the system clipboard or a clipboard manager.

## Away from the LAN

Computers on the same tailnet can pair directly without joining a LAN first. Open **Add device → Tailscale** on both computers to discover online FlitKin computers over Tailscale (TCP port 27485), or enter a Tailscale IP or MagicDNS name manually if the `tailscale` CLI isn't installed or the tailnet is large. Compare the six-digit verification code and peer Tailscale details on both screens before confirming. Confirmed Tailscale pairings create trusted devices with **Automatic (prefer LAN)** routing and save the verified Tailscale address automatically; shared folders and clipboard permissions remain off until granted separately.

**Pairing saved** means both devices saved the pairing. FlitKin checks the separate data connection on TCP 27484. If it’s **Not verified**, check access to that port and choose **Retry connection** on the result screen. You can also open **Connection → Connection diagnostics**. The computer that joined can test the saved address even before a standby connection opens. If identities don’t match, stop and compare fingerprints instead of pairing again.

**On demand** is normal for a phone. Test from the phone. To send files to it or access its shared folders over Tailscale, enable remote receiving for this computer on the phone. Also allow Tailscale access for each shared folder.

Temporary Tailscale discovery lasts five minutes while the tab or `flitkin pair --tailscale` stays open. Once a request arrives you have two minutes to confirm, even at the end of discovery. **Always discoverable on Tailscale** in the pairing tab or **Settings → Background service** lets the daemon accept requests in the background. Leave it off on shared networks unless required. Confirmation is still mandatory. For [Android](android.md), display the Android QR code or give the phone the computer’s Tailscale address. Remote receiving and folder access need separate permissions.

**Already paired?** Select **Automatic** for the trusted device on each computer. You can also enable Tailscale for a known computer in the discovery list. No new pairing is needed. If LAN is unavailable, FlitKin checks candidate addresses from local Tailscale status against the original device identity on TCP 27484. If no match is found, retry or enter the IP or MagicDNS name in connection details. **LAN only** stops remote connections. The last address remains an inactive hint until you enable the route again; removing trust clears it.

When this computer initiates connections to paired computers, FlitKin uses one shared subscription to the local `tailscale` CLI if supported. When Tailscale reports a peer offline, FlitKin limits background Tailscale retries to one every five minutes. An online notification triggers an immediate attempt. If status is unavailable or the peer is online but FlitKin cannot connect, retries gradually slow to once a minute. Manual reconnects and sends can still proceed immediately. Only a verified FlitKin connection marks a peer connected.

In automatic mode, when the LAN connection returns and Tailscale is disconnected, FlitKin checks the peer's Tailscale address over the verified LAN connection, even if the old address is offline. A manual reconnect retries the missing Tailscale connection while keeping the LAN connection open.

If the verified Tailscale connection stays up while the LAN is unavailable, FlitKin keeps checking the peer's LAN address even if Tailscale reports the peer offline. After half an hour it asks at most once every 15 minutes on a stable network. Local discovery continues, and a network change or wake from sleep triggers a fresh check.

## Share without pairing

Open **Quick share** (**Temp transfer** in compact navigation).

- **Both devices have FlitKin:** Choose **Encrypted direct** (**FlitKin**) or **Send once** in the first-run guide. Verify the recipient. The pickup code expires after transfer. The recipient keeps the files. No pairing is needed.
- **The recipient has no app:** Choose **Browser download** (**Unencrypted**). The link uses **cleartext HTTP** and exposes the link, names and content to network observers. Use only non-sensitive files on a trusted network.

Keep approval enabled. Verify the requester before accepting. A link can be claimed once in two minutes. A globally routable IPv6 address, such as one on a campus network, may be reachable from outside your subnet. FlitKin always requires approval for these links. Keep the window open until downloads finish. The browser chooses the destination and provides no save receipt.

## Closing the window

The per-user `flitkind` continues receiving files, running submitted jobs and syncing the clipboard with authorized peers. If a clipboard channel it opened drops while the peer stays online, the service retries at intervals of about 1, 2, 4 and 8 seconds before returning to the normal 30-second schedule.

On Windows and Linux desktops with a tray, choose **Quit** and confirm to stop the background service. The managed macOS installation uses a login service that launchd keeps running. It has no FlitKin tray quit command. For a Mac update, follow the [installation guide](installation.md).

The service checks eligible offline or idle phones on the LAN about every 15 seconds, even without a window. It skips sleeping phones. For phones in adaptive standby, FlitKin checks the existing connection as needed and skips the separate 15-second check. When Bluetooth is available and permitted, it can advertise encrypted reconnect information for up to two minutes after startup, a lost connection, a network change or computer wake. The phone still needs a working network route.

**Sleeping** is the phone’s last report, not a guarantee that the connection still works. To check a sleeping phone’s LAN connection without sending anything, right-click its card and choose **Check connection**. When you send to a sleeping phone over the LAN, the service checks the existing connection and can wait up to two minutes to reconnect before offering the file. You can stop the pending job. If the network is unavailable, unlock the phone and reconnect it to Wi-Fi. Reconnecting never resends an earlier offer.

Check device and transfer status with the [CLI](cli.md) or reopen the app. Unsubmitted selections, foreground pairing and browser shares end with the window.

Open **Settings → Background service** (**Service** in compact navigation) to see the service status and version. To restart it, finish transfers and pairing, end any quick shares and stop video streaming. Choose **Restart service**. Device connections drop briefly. The window stays open and reconnects automatically. If the service is busy, try again when it’s idle.
