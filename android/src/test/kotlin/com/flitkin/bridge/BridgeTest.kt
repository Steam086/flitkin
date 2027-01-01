package com.flitkin.bridge

import org.junit.Assert.*
import org.junit.Test
import java.io.IOException
import java.net.Inet6Address
import java.net.InetAddress

class BridgeTest {
    @Test fun onlyNamesakesShowFingerprintSuffixesAcrossConnectionStates() {
        val first = Computer("12348b5f", "电脑")
        val other = first.copy(pin = "56789abc")
        val unique = first.copy(pin = "11118b5f", name = "平板")
        val state = BridgeState().withControls(setOf(first.pin))
        fun tags(vararg peers: Computer) = state.peerStatuses(peers.toList(), emptySet())
            .associate { it.peer to it.nameTag }

        assertEquals(mapOf(first to "#8b5f", other to "#9abc", unique to null), tags(first, other, unique))
        val collision = other.copy(pin = "56788b5f")
        assertEquals(mapOf(first to "#48b5f", collision to "#88b5f"), tags(first, collision))
        assertNull(tags(first, unique)[first])
    }

    @Test fun controlOnlyMacStaysVisibleUntilItsReceiveChannelOpens() {
        val mac = Computer("mac", "Mac")
        val state = BridgeState().withControls(setOf(mac.pin))
        val waiting = state.peerStatuses(listOf(mac), emptySet()).single()
        assertTrue(waiting.online)
        assertFalse(waiting.canSend)
        assertTrue(waiting.waitingForInbox)

        val ready = state.peerStatuses(listOf(mac), setOf(mac.pin)).single()
        assertTrue(ready.online)
        assertTrue(ready.canSend)
        assertFalse(ready.waitingForInbox)
    }

    @Test fun readyPeersComeFirstEvenBeforeHeartbeatAndOnlyPairedPeersAreListed() {
        val mac = Computer("mac", "Mac")
        val tablet = Computer("tablet", "平板", phoneAddress = "192.168.1.8")
        val phone = Computer("phone", "手机", phoneAddress = "192.168.1.9")
        val state = BridgeState().withControls(setOf(tablet.pin, "removed"))
        val statuses = state.peerStatuses(listOf(mac, tablet, phone), setOf(phone.pin, "removed"))
        val online = statuses.filter { it.online }
        assertEquals(listOf(phone, tablet), online.map { it.peer })
        assertEquals(listOf(phone), statuses.filter { it.canSend }.map { it.peer })
        assertFalse(online.last().waitingForInbox)
        assertFalse(statuses.single { it.peer == mac }.waitingForInbox)
    }

    @Test fun activeTileIncludesWifiPause() {
        for (phase in Phase.entries) {
            val state = BridgeState(phase)
            assertEquals(phase != Phase.OFF && phase != Phase.STOPPING, state.enabled)
            assertEquals(phase == Phase.STARTING || phase == Phase.STOPPING, state.busy)
        }
    }

    @Test fun disconnectClearsStaleAddressesAndTransferButPreservesCount() {
        val state = BridgeState(Phase.ONLINE, "192.168.1.5", listOf(InetAddress.getByName("2001:db8::2") as Inet6Address), 7, 1)
        assertEquals(BridgeState(Phase.WAITING, count = 7), state.disconnected(false))
        assertEquals(BridgeState(Phase.BINDING, count = 7), state.disconnected(true))
    }

    @Test fun concurrentReceiptAndHeartbeatDoNotEraseLastResult() {
        val first = BridgeState(Phase.LISTENING, receiving = 2).received(true)
        assertEquals(1, first.receiving)
        val last = first.received(false).copy(phase = Phase.ONLINE)
        assertEquals(1, last.count)
        assertEquals(0, last.receiving)
        assertEquals(Receipt.FAILED, last.receipt)
    }

    @Test fun restoreOnlyWithAllConditionsMet() {
        assertTrue(shouldRestore(true, true, true))
        assertFalse(shouldRestore(false, true, true))
        assertFalse(shouldRestore(true, false, true))
        assertFalse(shouldRestore(true, true, false))
    }

    @Test fun failedBindBackoffIsBounded() {
        assertEquals(5000L, retryMillis(0))
        assertEquals(10000L, retryMillis(1))
        assertEquals(300000L, retryMillis(1234))
    }

    @Test fun filenameMustBePlainUtf8() {
        assertEquals("照片.jpg", validFileName("照片.jpg".encodeToByteArray()))
        for (bad in listOf("", ".hidden", "../a", "a/b", "a\\b", "x.", " x", "x\u202Egpj", "片".repeat(74))) {
            assertThrows(IOException::class.java) { validFileName(bad.encodeToByteArray()) }
        }
        assertThrows(IOException::class.java) { validFileName(byteArrayOf(-1)) }
    }

    @Test fun filenameLimitsIncludeExtensionAndAllowUnicodePunctuation() {
        val original = "Re: 项目回执 – 附件.pdf"
        val colon = assertThrows(IOException::class.java) { validFileName(original.encodeToByteArray()) }
        assertTrue(colon.message!!.contains("U+003A"))
        for (name in listOf(original.replace(':', '-'), "会议：纪要（中文）.txt", "图".repeat(72) + ".png")) {
            assertEquals(name, validFileName(name.encodeToByteArray()))
        }
        val tooLong = assertThrows(IOException::class.java) {
            validFileName(("图".repeat(72) + "a.png").encodeToByteArray())
        }
        assertTrue(tooLong.message!!.contains("220 UTF-8 bytes"))
    }

    @Test fun verifyWifiPrefixIncludingNonByteBoundaries() {
        val local = InetAddress.getByName("192.168.6.2")
        val peer = InetAddress.getByName("192.168.7.100")
        assertTrue(sameSubnet(local, peer, 23))
        assertFalse(sameSubnet(local, peer, 24))
        assertTrue(sameSubnet(local, local, 32))
        assertFalse(sameSubnet(local, peer, 32))
        assertFalse(sameSubnet(local, peer, null))
        assertFalse(sameSubnet(local, peer, 0))
        assertFalse(sameSubnet(local, InetAddress.getByName("::1"), 24))
    }
}
