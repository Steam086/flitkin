package com.flitkin.bridge

import org.junit.Assert.*
import org.junit.Test

class DeviceDraftTest {
    private val peer = Computer("a".repeat(64), "电脑",
        route = TailRoute("100.64.0.8", automatic = true, receive = true))

    @Test fun liveAddressUpdatesDoNotDirtyDraft() {
        val edit = DeviceDraft(peer)
        assertEquals("100.64.0.9", edit.resolved("100.64.0.9")?.host)
        edit.route = edit.resolved("100.64.0.9")
        assertFalse(edit.changed)
        edit.name = "  "
        assertFalse(edit.canSave(null))
        edit.name = "新名称"
        assertTrue(edit.changed && edit.canSave(null))
        edit.route = edit.route!!.copy(mode = RouteMode.TAIL)
        assertFalse(edit.canSave(null))
        assertTrue(edit.canSave("100.64.0.9"))
    }

    @Test fun manualVerificationIsBoundToExactAddress() {
        val edit = DeviceDraft(peer.copy(route = TailRoute("pc.example.ts.net")))
        assertTrue(edit.canSave(null))
        edit.route = TailRoute("100.64.0.8")
        assertFalse(edit.canSave("100.64.0.8"))
        edit.verified = "100.64.0.8"
        assertTrue(edit.canSave(null))
        edit.route = TailRoute("100.64.0.9")
        assertFalse(edit.canSave(null))
        edit.route = null
        assertTrue(edit.canSave(null))
    }

    @Test fun downgradeRevokesRemoteAccessAndCanBeUndoneBeforeSaving() {
        val edit = DeviceDraft(peer)
        edit.permanent = false
        assertTrue(edit.changed)
        assertNull(edit.resolved(peer.route!!.host))
        assertFalse(edit.desktop)
        edit.permanent = true
        assertFalse(edit.changed)
        assertEquals(peer.route, edit.resolved(peer.route.host))
    }

    @Test fun remoteControlsRequireAnAlreadyTrustedComputer() {
        val temporary = DeviceDraft(Computer("b", "临时电脑", expires = Long.MAX_VALUE))
        temporary.permanent = true
        assertTrue(temporary.changed && temporary.canSave(null))
        assertFalse(temporary.desktop)
        assertFalse(DeviceDraft(Computer("c", "手机", phoneAddress = "192.168.1.2")).desktop)
    }

    @Test fun iconOnlyEditsAreLocalAndReversible() {
        val edit = DeviceDraft(peer)
        assertFalse(edit.changed)
        edit.deviceIcon = DeviceIcon.ANDROID
        assertTrue(edit.changed && edit.canSave(null))
        assertTrue(edit.desktop)
        assertEquals(R.drawable.ic_computer, peer.icon)
        assertEquals(R.drawable.ic_android, peer.copy(deviceIcon = edit.deviceIcon).icon)
        edit.deviceIcon = DeviceIcon.DEFAULT
        assertFalse(edit.changed)
        assertEquals(R.drawable.ic_phone, peer.copy(phoneAddress = "192.168.1.2").icon)
        assertEquals(DeviceIcon.DEFAULT, DeviceIcon.fromId("unknown"))
        DeviceIcon.entries.forEach { assertEquals(it, DeviceIcon.fromId(it.id)) }
    }

    @Test fun deviceColorTracksDraftChangesAcrossTrustLevelsAndAutoAssignsDistinctDefaults() {
        val edit = DeviceDraft(peer)
        assertEquals(FolderPalette.SLATE, edit.folderPalette)
        edit.folderPalette = FolderPalette.AMBER
        assertTrue(edit.changed && edit.canSave(null))
        edit.permanent = false
        assertTrue(edit.changed)
        assertEquals(FolderPalette.AMBER, edit.folderPalette)
        edit.permanent = true
        assertEquals(FolderPalette.AMBER, edit.folderPalette)
        edit.folderPalette = FolderPalette.SLATE
        assertFalse(edit.changed)

        val tempEdit = DeviceDraft(Computer("t", "临时设备", expires = Long.MAX_VALUE, folderPalette = FolderPalette.TEAL))
        assertFalse(tempEdit.changed)
        tempEdit.folderPalette = FolderPalette.PLUM
        assertTrue(tempEdit.changed && tempEdit.canSave(null))

        assertNull(FolderPalette.find("unknown"))
        assertEquals(FolderPalette.SLATE, FolderPalette.fromId("unknown"))
        assertEquals(FolderPalette.PLUM, FolderPalette.fromId("plum"))
        assertEquals(FolderPalette.INDIGO, FolderPalette.fromId("indigo"))
        assertEquals(FolderPalette.ROSE, FolderPalette.fromId("rose"))

        val used = mutableListOf<FolderPalette>()
        val assigned = List(8) {
            FolderPalette.nextDefault(used).also { used += it }
        }
        assertEquals(
            listOf(
                FolderPalette.SLATE,
                FolderPalette.AMBER,
                FolderPalette.TEAL,
                FolderPalette.PLUM,
                FolderPalette.CLAY,
                FolderPalette.INDIGO,
                FolderPalette.ROSE,
                FolderPalette.SLATE
            ),
            assigned
        )
        assertFalse(FolderPalette.GRAPHITE in assigned)
        assertEquals(
            FolderPalette.TEAL,
            FolderPalette.nextDefault(
                listOf(
                    FolderPalette.SLATE,
                    FolderPalette.AMBER,
                    FolderPalette.PLUM,
                    FolderPalette.CLAY,
                    FolderPalette.INDIGO,
                    FolderPalette.ROSE
                )
            )
        )
    }

    @Test fun showOnlyEstablishedLinksNotConfiguredRoutes() {
        val state = BridgeState(online = setOf("a"), tailOnline = setOf("b"))
        assertEquals(listOf(HistoryValue.LAN.stored), state.deviceLinks("a", emptySet()))
        assertEquals(listOf(HistoryValue.LAN.stored, "Tailscale"), state.deviceLinks("b", setOf("b")))
        assertTrue(state.deviceLinks("c", emptySet()).isEmpty())
    }
}
