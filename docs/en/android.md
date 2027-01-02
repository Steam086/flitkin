# FlitKin for Android

[简体中文](../zh-CN/android.md)

On Android 12 or later, [install the APK](installation.md), turn on FlitKin and connect both devices to a network that allows them to reach each other. Two Android devices can transfer directly on the same private IPv4 subnet.

On first launch, tap **Turn on FlitKin** to start adding a device. For a single exchange, choose **One-shot transfer** and use a QR or pickup code without adding a device. Neither option needs internet access on the same Wi-Fi or hotspot. **Explore first** takes you to Home without turning on receiving.

Open **Settings → Welcome guide** for the full guide at any time. If you can’t find or connect to a device, tap **Open Help** at the bottom for troubleshooting steps.

When Battery Saver is on or the current display refresh rate is 60 Hz or lower, bottom sheets use shorter transitions without bounce or back-gesture scaling. Button feedback stays the same.

## Add a device

**Away from the LAN:** Connect both devices to the same Tailscale network and include FlitKin in the phone’s VPN. Open **Add device → Tailscale** on the computer, or run `flitkin pair --tailscale --qr` in a private terminal. On Android choose **More ways to pair → Pair over Tailscale**. Scan the QR code, or enter a Tailscale IP or full MagicDNS name. Compare the six digits on both devices before confirming long-term trust and automatic routing. The phone then tests the data connection. If you entered a MagicDNS name, the phone keeps it so it can follow address changes.

**Pairing saved on both devices** confirms trust, not file transfer. If the file connection fails, follow the advice on the pairing screen, then tap **Retry data check**. This tests the saved computer over Tailscale without pairing again or sending files. Open **Connection** to review the address and mobile data setting. After a successful test, expand **Connection diagnostics** for network and timing details. Testing doesn’t enable remote receiving, folder access or clipboard sync.

If the phone didn’t receive the computer’s save confirmation, check the device lists on both sides before tapping **Test connection**. For port and VPN checks, see [Troubleshooting](troubleshooting.md#tailscale-pairs-but-cannot-transfer).

You can open **Nearby devices** before your phone joins Wi-Fi. If a computer is advertising an invitation over Bluetooth, you can see its temporary ID. Bluetooth helps with discovery but can’t complete pairing on its own. Connect both devices to the same Wi-Fi or have the computer join the phone’s hotspot. The phone searches the new network for the rest of the countdown. If the computer’s invitation stops working after it switches networks, reopen **Nearby devices** on the computer.

Keep **Nearby devices** open on both screens. When your phone finds the desktop app and can reach it over the LAN, it shares a temporary phone ID with that computer. Match **Phone · XXXXXX** on the computer with the ID on the phone’s computer card. You can tap **Pair** on the phone or click **Invite to pair** on the computer. If invited, tap **Enter pairing code** on the phone. In either case, enter the code shown on the computer.

1. Turn on FlitKin. Under **Devices**, tap **Nearby devices** or **More ways to pair → Scan**. Show a QR code with **My QR code** on another phone, or **QR / pairing code** or **Add device** on a computer. You can also enter a pairing code manually.
2. Compare the new six-digit verification codes before confirming on both screens. Approve each incoming batch from a temporary device within 60 seconds. The pairing expires after 24 hours. Files from trusted devices arrive automatically.
3. **Receiving is on** describes this phone. Each device shows its own connection and trust status. **Connects on send** means FlitKin will try the connection when you send. The other device may be offline. Tap its name to check the fingerprint, connection and permissions. Save or discard any device changes before opening **Shared folders**. Unpairing stops transfers and clears that device’s folder grants, clipboard permissions, remote settings, favorites and recent folders. Files and transfer history stay on the phone.

If you removed the phone only on the computer, open **Nearby devices** on both devices. On Android, match the temporary ID and tap **Pair again**. Enter the pairing code from the computer, then compare the new verification codes and confirm on both devices. You can keep the existing record on the phone. This option appears for an offline computer with a current invitation when its saved settings allow LAN connections. When you pair the same device again, trusting it keeps its existing folder access, clipboard permissions and remote settings. Choosing temporary revokes those permissions and clears the remote settings. Both choices clear favorites and recent folders for that device.

Home shows up to two rows of device cards, usually four devices or two on narrow screens or with large text. Tap **View all devices** to scroll through the full list, send files or manage a device. When you open Home or the device list, devices you can send to appear first. Cards stay in place as connections change. A gray dot means the device isn’t connected. You can still tap **Send** on a device marked **Connects on send**.

FlitKin asks for camera access only when you tap **Scan** or **Scan QR code**. To pair without the camera, choose **Scan from photos**. To receive a temporary encrypted transfer, select a nearby transfer, enter the address or paste the invite code. If Android stops showing the permission prompt, tap **Open app settings**, allow camera access under **Permissions**, then return to resume scanning.

For a paired computer, keep the computer awake and its FlitKin service running. The window can stay closed. Tap **Reconnect** on the phone once. FlitKin checks immediately and retries for about 15 seconds. Repeated taps share the same attempt. **Waiting for receiver** means the computer has responded but the file channel is not ready. For a LAN transfer, wait for **Ready to receive** before sending.

Grant nearby device access for optional Bluetooth discovery and notification access for background alerts. Use the system picker to select individual photos, files or a folder.

## Send files or text

- Tap **Send** at the bottom or on a device card. Both open **Photos and files**. The device button preselects that recipient. Download cloud files locally first if their size or contents cannot be read.
- Switch to **Text** to type, paste, or clear a draft. **Computer clipboard** replaces the clipboard contents on one computer. **TXT file** can go to multiple devices. You can change the delivery method with the keyboard open and scroll to see more devices.
- When sharing with FlitKin from your gallery or file manager, **Quick send** lists only trusted computers. Check the destination and mode before tapping a computer to send. For temporary devices, phones or multiple recipients, tap **More devices**. If there are no trusted computers, select recipients directly in the device list and confirm.
- To send files or a TXT file to a specific folder, select one trusted device and tap **Upload to a shared folder** under its name. This also works from the tray and the full system share recipient list. Open a writable share, navigate to the destination and tap **Upload here**. For upload-only shares, tap **Drop files** without browsing. The regular send button still uses the device’s inbox.
- Once an upload starts, you can go to the home screen or switch apps. View progress or stop the upload on FlitKin’s Home tab or in the **Outgoing files** notification. Turning off receiving or ending the app process interrupts uploads. If you don’t see confirmation, check transfer history and the destination folder before retrying. Reopening the send sheet shows the same upload. The Home tab keeps results until you dismiss them or the process ends, even with notifications off. Only confirmed items leave the draft or tray.
- Expand the preview to review or remove files. When you select multiple recipients, the numbers show the sending order and the estimated total appears below the list. If a mode takes only one recipient, choose which one to keep.
- If a photo or file transfer is interrupted, tap **Retry** on the home screen or open **Send** on the device card. Each device keeps its own unconfirmed files, separate from the tray. Tap the file count to review a batch. **Remove** clears that batch for this device only, without deleting the originals. Closing the result does not remove the files from the list. The list lasts only while the app process is running.
- Expand a running transfer to review the queue. Skip the current recipient or stop all remaining sends.
- **Transfer history → Incomplete sends** shows the confirmed count for each device and the first unconfirmed file name. If the name is unavailable, you’ll see the number of unconfirmed files instead. A missing receipt doesn’t mean the file is missing. Check the destination folder before you retry. If FlitKin can’t verify the selection, select only the missing files again or share them again from the original app.
- For one exchange without pairing, choose **One-shot transfer**. You can select files, scan a QR code or enter pickup details before joining a network. Bluetooth isn’t required. Once both devices have FlitKin turned on and share a Wi-Fi network or hotspot, tap **Create temporary transfer** or **Receive** and keep the sheet open. If you scanned a QR code offline, tap **Receive** before it expires. The recipient must accept the files. Leave the approval option on to confirm pickup on the sender’s device too.
- To send later, add items to the tray. Tap **+** on the tray to add files. A tray entry may point to the original document or hold an app-private copy. Moving the original or revoking access can invalidate the entry. Add it again if needed.
- The tray removes a file after all selected recipients confirm it. A lost receipt may leave a delivered item in the tray. Verify the destination before resending. Removing a tray entry preserves the original document.

## File version checks

FlitKin reads each file once to prepare the preview. This can take time for large files, but the check does not create a second copy. For each recipient and retry, FlitKin checks every block against that preview before sending it. This also applies to one-shot transfers. A tray reference is checked when you prepare to send, not when you add it to the tray.

If a file changes or can no longer be verified, FlitKin stops the remaining transfers. **Files already received stay on the recipients’ devices.** Check the results for each device, select the intended version again and send only to the devices that still need it. If another app keeps editing the file, export a separate copy first.

## Receive and find files

For temporary devices, review the sender and scroll through the file list. The countdown, **Decline** and **Receive** stay at the bottom. The request is declined automatically when time runs out.

Allow **Incoming files** notifications to follow progress in the background. A completed notification shows the sender and file name or count. Android may group notifications or hide details on the lock screen. Tap a single-file notification to open the file.

The incoming card lets you open a file again or view its location. In **Transfer history**, search by file name within the selected direction and device. Use **Back to latest** to return to the newest results.

To forward a received file or download, choose **⋮ → Send to…**. To send several, touch and hold a file, select the others and tap **Send to…**. FlitKin checks the local copies against the recorded names, sizes and any saved file digests before opening a new draft. If a check fails, deselect that file or choose it again. FlitKin won’t skip it or fetch another copy. Review the draft, choose recipients and confirm. **Share** still opens Android’s share sheet.

Sent records keep only the receipt. Choose **⋮ → Choose file again…** to start an empty draft, select the original file and confirm the recipients.

In **Settings → Destination folder**, open the current directory, choose a different writable folder or restore `Downloads/FlitKin`. If Android blocks the root of a drive or Downloads, choose a subfolder. Canceling leaves the destination unchanged.

## Background receiving

Choose a mode in **Settings → Background operation**, then turn on FlitKin from the home screen or Quick Settings. A mode change takes effect at the next start.

If FlitKin disconnects or receives files late when you switch apps or lock your phone, tap **Settings → Background operation → Battery settings** or **Open battery settings** in the welcome guide. Try **Unrestricted** or **No restrictions** for FlitKin. The label varies by phone. This is optional and may increase battery use. The first-launch guide skips this tip if battery optimization is already off.

- **Temporary** waits ten minutes on a normal start and stops after two idle minutes following use. Starting from a send or system share can open a shorter session.
- **Background** keeps a foreground service available for LAN receiving. Screen-off boost can reduce delays at the cost of battery life. Deep sleep and network restrictions can still delay requests.
- **Background Bluetooth reconnect** (under **Settings → Hotspot and Bluetooth**) is on by default once Nearby devices permission is granted. When the network changes or a transfer is pending, FlitKin briefly scans for offline trusted computers using Bluetooth Low Energy. Scans run only while receiving is on and the screen is awake. They stop as soon as the computers reconnect or the screen turns off.
- Turn on **Keep phone connections active** when another phone cannot find this one. Restart the session. Turning FlitKin off stops listening. Removing the Quick Settings tile alone leaves the service unchanged.

## Find files on this device

In **Files**, tap **On this device** or **Other devices** to collapse or expand the group. Tap an online device name to collapse or expand its folders separately. FlitKin remembers these choices when you switch screens. Long-press a device name for details.

Tap **Add folder** next to **On this device**. Use the Android picker once for each ordinary local subfolder you want to browse. FlitKin keeps read access to those folders, not the whole drive. You don’t need to pair a device or turn on receiving.

In **Files**, the line below each local folder name shows its parent path. If space is tight, the nearest folders stay visible. Open a folder and tap its name at the top to see the full path. Tap any ancestor within the folder you added to go there.

In any local folder, choose **View and sort → Grid** to browse by icon or **List** to see more details. Local and shared folders use the same view, sort order, thumbnail settings and video player. Tap a supported photo or PDF to preview it, or a video to play it. To send a local file, tap the send button in **List** view or choose **⋮ → Send** in **Grid** view.

When you reopen a local folder, FlitKin can show recently cached thumbnails for unchanged files. Refresh the folder to reload them.

With thumbnails on, local folders, search results and the preview strip use cached or Android-provided video covers. The grid shows the duration when Android supplies it. If no cover is available, you’ll see a video icon. FlitKin only extracts a video frame when you select that video for preview. For photos, it can generate a thumbnail from the original if Android has none.

Adding a folder here doesn’t share it. If it contains a shared folder or sits inside one, the existing permissions still apply. Tap **My shares** to review them. Long-press a local folder or tap **⋮** beside it to see its full path and access level. Long-press a subfolder to see its location. Choosing **Remove from list** and confirming clears the reference and search index, not the files, shares or destination folder. If Android revokes access, choose the folder again.

Inside a local folder, search covers that folder and its subfolders. Tap a folder to enter it. Tap a file name or thumbnail to preview a supported photo or PDF, play a video or open another file in a compatible app. Use **⋮ → Send** to send a file from the results.

On the main **Files** screen, tap the search icon and type part of a name to search all your local folders and transfer history. Matches are grouped by source, with up to five shown per group at first. Tap the button below the group to see the rest, or the up arrow beside the heading to collapse it. Long-press a match for its name and full location. Tap a local file to open it, or tap its send button to review the file and choose recipients. Refresh to find recent changes. Large folders can return partial results.

Tap **On device and history** below the search field before or after typing. Choose local folders, transfer history or any combination of trusted devices, then tap **Done**. Turn on FlitKin to select devices. **All locations** includes the devices available when you select it. A new device coming online won’t be added automatically.

Selected computers that support remote search receive your search terms as you edit them. Clearing the field, refreshing, opening a result and returning, or a selected device going offline keeps your selection. Leaving search restores the default. Only readable shares are searched. You can retry one device while using results from the others. FlitKin checks access and the item again before opening a remote match.

## Browse and share folders

When shared favorites are available, **Files** shows up to three above **On this device**. Each entry identifies its device and location. Tap an entry to open it or long-press it for details. Tap **View all favorites** to see the rest. Under **Other devices**, each trusted device appears with the folders it shares with you. Tap a folder to open it or long-press it to see the device and your access level. To check for changes on one device, tap **⋮ → Refresh their shares** beside its name. Upload-only folders accept files without showing their contents. Long-press a folder for details or a file to start selecting files. Use **View and sort → Grid** to browse by icon. The column count adapts to screen width and text size. The compact five-column grid hides file sizes. Switch to **List** for more details.

In a local or shared folder, tap the folder name at the top to see the path and jump to a parent folder. Shared folders also show the device name, access level and connection type. With **Allow additions**, tap **+** to choose **Upload files** or **New folder**. Pull down at the top of the file list or tap **⋮ → Refresh** to reload it. Choose **⋮ → Exit local folder** or **⋮ → Exit shared folder** to leave all levels at once.

Tap the star in a shared folder (or **⋮ → Favorites and recents** on narrow screens or with large text) to manage that share’s **Favorites** and **Recent folders**. Choose **Add this folder to favorites**, or choose **Add to favorites** from a file’s **⋮** menu or a folder’s details. Tap a saved entry to reopen it. Videos play directly, photos and PDFs open in preview when supported, and other files are highlighted in their folder. Use **×** to remove one entry or scroll to the end of either list to clear it for this share. Neither action deletes files.

This phone keeps up to 128 favorites and the 32 most recently visited folders per trusted device. The main screen shows favorites only while FlitKin can verify access to the share. Recent folders stay inside each share. FlitKin checks access again and looks up each path under the original grant. If a file’s size or modification time changed, find it again and add the new version. Removing trust or pairing again clears both lists for that device. To free space even when a share is unavailable, open the device settings and confirm **Clear all favorites for this device**. This includes hidden favorites and keeps recent folders and files.

In search results, tap a shared folder to enter it or a file to preview it or play a video. If neither is supported, FlitKin highlights the file in its folder. To locate any match, tap the path below its name or choose **⋮ → Show in folder**. Swiping through media stays within that folder. Closing a preview takes you back to where you opened it.

**Back** (← or the system gesture) retraces the folders you entered after choosing a result, then returns to the results. Press Back again to return to where you started the search. Moving up past the first folder you opened from search keeps the results one Back away.

In list or grid view, tap a video to stream it directly from the shared folder, even if you’ve downloaded a copy. FlitKin uses Android’s built-in player unless you’ve chosen another player or enabled **Always choose a player**. Choose **⋮ → Preview** to browse covers without playing. Swiping from a photo to a video also shows its cover. Tap Play there to start watching.

In the built-in player, double-tap the video to pause or resume playback. Tap once to show or hide the controls at the bottom, even when paused. If the video supports seeking, drag the timeline to jump to a different position. Leaving the app pauses playback. When you return to a local video, FlitKin checks that the file is unchanged and still accessible. Tap **Play** to continue where you paused.

- **Change speed** by tapping the current speed (initially **1×**) at the bottom. Choose from seven speeds between **0.5× and 2×**. During playback, hold the right half of the video for **2×** and release to return to your selected speed. Changing speed while paused keeps the video paused.
- **Adjust volume** by swiping up or down on the right half of the video, or hold the speaker button to open the volume slider. Tap the speaker to mute or restore the previous volume. These controls leave the phone’s system volume unchanged.
- **Close the panel** by tapping the check mark, tapping the video, or pressing Back. During playback it fades after a few seconds of inactivity. It stays open while you hold a control or pause the video.

Tap **Playback mode** to the left of the speaker to switch between **Play in order** and **Repeat one**. The player opens in **Play in order** and stops after the last video in the loaded list. **Repeat one** loops the current video. The selected speed, volume, mute setting and playback mode carry over to the next video and reset when you close the player.

The built-in player automatically enters landscape full screen for wide videos. Portrait and square videos keep the original orientation setting. If you choose **Full screen** yourself, the screen follows the video as you switch tracks. Square videos use the original setting. The player respects your full-screen choice until you close it. Some large screens and split-screen windows may not rotate.

When you open a video from a folder, pressing Back or using the back gesture closes the player even in full screen. FlitKin restores your orientation setting and your place in the folder. If the adjustment panel is open, the first Back action closes just the panel. To keep watching outside full screen, tap **Exit full screen**.

Format support depends on your device. To switch players, tap **Open with another app** in the preview or **Switch player** after a playback error. Choose **Just once** or **Set as default**. External players need random access to Android `content://` files for seeking. FlitKin never starts a download on playback failure.

Inside a shared folder, search starts when you type. For computer shares with remote search, FlitKin sends the search terms over the authenticated connection to that computer and receives up to 256 matches. FlitKin does not save the terms in logs or access history. For a folder shared by another phone, FlitKin searches file names on this phone. Refresh to see recent changes. Some video covers may appear only when you open a preview.

When you stop scrolling, FlitKin loads visible thumbnails first, then nearby ones when idle. If a transfer breaks or a thumbnail fails to decode, FlitKin retries just the missing images up to twice. Scroll back to see images you passed before they loaded. You don’t need to refresh the folder.

Tap a photo in a local or shared folder to preview it. Swipe left or right to browse. FlitKin fits the whole photo on screen, so you may see space at the sides. A cached thumbnail can appear first and sharpen as the preview arrives. With thumbnails on, tap a photo or video in the strip at the bottom, or drag the strip and release to select the item in the center.

The strip loads visible photos and video covers as you drag, even while the main preview is loading. Over Tailscale, turn on **Remote thumbnails** in **Settings → Folder preferences** to see the strip. This can use mobile data. If Android has no cover for a local video, select the video to see a frame.

Tap the photo once to hide the toolbar, filmstrip and system bars. You can keep swiping in this view. Tap again to bring the controls back. Double-tap the part you want to see more closely, then drag to pan. Double-tap again to fit the whole photo on screen. You can also pinch to zoom. Zooming in can request more detail.

Turning off **Photo and video thumbnails** in **Settings → Folder preferences** doesn’t disable previews, swiping or preloading. On a LAN connection to a computer, FlitKin preloads the next and previous photos first, even across directory pages. Once you swipe, it prioritizes photos in that direction. It skips preloading over Tailscale, from another phone, in Battery Saver and under thermal or memory constraints.

Choose **Download to phone**. Keep receiving on while you browse, queue other files, switch apps or lock the phone. Check **Downloads** on Home or tap the progress notification. Closing a folder leaves the queue running. Turning off receiving or ending the app process stops it.

Use **Stop download** to stop a task. Check how many files were saved and how many bytes were kept. For a resumable file, retry the same version within 24 hours. FlitKin checks the saved part before continuing. Discarding it or losing the resume point requires a fresh download. To open a local copy, check its location or download again, choose **⋮ → Local copy** for a downloaded video. For other files, tap the item marked **Downloaded**.

To share from Android, open the **Files** tab and tap **⋮ → Share with this device → Add** beside the recipient, even if it’s offline. Choose a local subfolder and review the peer, [access level](desktop.md) and expiration. The default foreground-only policy interrupts access when switching apps. Choose access while running or open for ten minutes if needed. Temporary access requires receiving to be on and at least one unexpired folder grant that isn’t individually paused. It applies to all such folders for this peer without extending their grants. New shares default to one hour. In **My shares**, open a folder and choose **Duration** to set a new period from the time you save or allow permanent access. Leave the current expiry selected to keep the original deadline. If Android has revoked folder access, remove the share and select the folder again.

Tap **My shares** to check each folder’s current access and the reason for any restriction. Tap the current mode (such as **Sharing paused**) at the bottom of the device card to change **Availability**. Tap **⋮ → Share with this device** beside a device in **Files** to review just its permissions and access log. Pausing the device blocks all its folders. Resuming it leaves individually paused folders paused. Expand repeated entries in **Access log** for times and access decisions. Check **Transfer history** for completed transfers.

Remove folder access before replacing the folder. Copies already saved on another device cannot be recalled.

## Clipboard and remote connections

- **Write to one computer.** Share text or a screenshot with FlitKin, choose **Copy to clipboard** in Quick send, then tap the computer to replace its clipboard. The computer grants text and image writes separately.
- **Copy a screenshot in one tap.** With a default computer, a device shortcut or a dedicated share target, check the computer name on the image preview’s clipboard button. Tapping the computer card sends the original image. Send images above 32 MiB as files.
- **Long text.** FlitKin accepts up to 1,048,576 UTF-16 code units as inline text. A supplementary character such as many emoji takes two units. If you exceed this limit, save the text as a file first. Once in the preview, text above 1 MiB in UTF-8 goes to the computer as a TXT file when you tap its card.
- In **Settings → Quick send**, check the default computer, shortcuts and dedicated share targets. Tap **Send clipboard** in the notification to preview the text. You can take a screenshot of this preview. With instant sending enabled, the text goes straight to the default computer. If the source app marked the text as sensitive, FlitKin always asks for confirmation and blocks screenshots. If instant sending detects more than 1 MiB of UTF-8 text, it prompts you to send a TXT file. It leaves the computer clipboard unchanged.
- **Choose what to share and receive.** Open **Manage device** for a trusted device. Review the permissions under **Clipboard sync**, then tap the row. Select text, images or both separately for **Share from this phone** and **Receive on this phone**. Tap a selected type to clear it. Go back to **Manage device** and tap **Save**.
- **Share for up to 10 minutes.** In the Quick send preview, check all devices listed on the **Share** button before tapping it. Opening FlitKin never publishes your clipboard. Shared copies are limited to 5 MiB, including images after conversion to PNG.
- **Copy on this phone.** Unlock the phone and tap the notification, or choose **Copy text** or **Copy image** above the device list or on the sender’s **Clipboard sync** screen. Check whether the copy is direct or shared, its type, size and remaining time. The prompt keeps the contents private. When no copy is pending, **Pull clipboard** requests the latest available copy from that device.
- **Ignore a request.** Choose **Ignore** to dismiss the current prompt on this phone and keep the clipboard unchanged. You can still pull a shared copy while it is available. For a direct request, ask the sender to send it again.
- **Copy long text in parts.** Each part holds up to 128 KiB of UTF-8 text. Paste the current part before copying the next. Choose **Stop copying** to discard the remaining parts and keep what you already copied. You can also ignore a request or stop copying from the notification.
- **Pending copies.** Automatic copying pauses during a multipart copy. When you finish or stop, FlitKin shows valid direct requests first, then the latest shared copy. Confirm each pending copy separately. Waiting or copying another part does not extend the original time limits of 5 minutes for direct requests and 10 minutes for shared copies. Disconnecting the sync channel or changing permissions clears pending copies for that device.
- **Automatically copy short text.** Select **Text** under **Receive on this phone** to see this switch. Clearing **Text** pauses auto-copy without changing the saved setting. If it was on, selecting **Text** again resumes it. Enable auto-copy only for trusted sources. It can replace what you just copied. While the screen is on and the phone is unlocked, only shared text under 64 KiB and less than 2 minutes old is eligible. Unlocking can also trigger automatic copying if the original connection is still active. Images, direct requests and copies recovered after reconnecting require confirmation. Once you accept a direct request, shared text received during the transfer or while copying in parts also requires confirmation.
- **Already trusted?** On the computer choose **Automatic** for the phone. On the phone open the computer’s **Connection** settings and add Tailscale. FlitKin can use an address learned on the LAN or try matching the name through the VPN’s MagicDNS. If that fails, scan the computer’s Tailscale QR or enter its IP or full MagicDNS name. Wait for the identity and data check before saving a new address.
- **Mobile data** permits use of a cellular or unidentified VPN connection. **Remote receiving** keeps the phone available for incoming transfers away from the LAN. Both default to off. An on-demand phone can send without remote receiving. Folder grants and clipboard sync remain separate. Phone-to-phone folder access requires the LAN. For a computer to access phone folders over Tailscale, enable remote receiving for that computer and allow Tailscale access for each folder.
- In standard background mode, FlitKin pauses periodic Tailscale heartbeats to computers while the screen is off and checks existing connections on wake. For computers that stay offline, retries slow down and may pause while the phone is locked. While the screen is on, FlitKin renews clipboard connections during standby checks. Unlocking the phone checks the clipboard connection and restores it promptly if needed. Copies recovered after reconnection still require confirmation.

If a device stays offline, see [Troubleshooting](troubleshooting.md).
