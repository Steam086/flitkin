package com.flitkin.bridge

import android.os.Build
import android.system.ErrnoException
import java.time.Instant
import org.json.JSONArray
import org.json.JSONObject

internal enum class LogEvent(val key: String) {
    HEALTH("diagnostics.health"), PREVIOUS_EXIT("app.previous_exit"), SERVICE_NETWORK("service.network"),
    ONESHOT_SEND("oneshot.send"), ONESHOT_RECEIVE("oneshot.receive"), STREAM("stream.session"), CLIP_CHANNEL("clipboard.channel"),
    START("app.start"), CRASH("app.crash"), LANGUAGE("config.language"),
    INITIALIZE("config.load"), IDENTITY("config.identity"), DEVICES("config.devices"),
    NOTIFICATION("os.notification"), TILE("os.tile"), POWER("os.power"), FILE_OPEN("os.open"),
    FILE_PICKER("os.picker"), SHARE_INTENT("os.share"), SHORTCUT("os.shortcut"), CLEANUP("storage.cleanup"),
    DESTINATION("config.destination"), PREVIEW("folder.preview"), RELAY("lan.relay"),
    DISCOVERY("lan.discovery"), BLE("lan.bluetooth"), PROBE("tailnet.probe"),
    UPLOAD("transfer.upload"), DOWNLOAD("transfer.download"), LAN_DENIED("permission.lan"), BLE_DENIED("permission.bluetooth"),
    CAMERA_DENIED("permission.camera"), NOTIFY_DENIED("permission.notification"),
    DOCUMENT_DENIED("permission.document"), EXPORT("diagnostics.export"),
    SERVICE_START("service.start"), SERVICE_READY("service.ready"), SERVICE_STOP("service.stop"),
    LAN_ATTEMPT("lan.attempt"), LAN_INBOUND("lan.inbound"), LAN_REFRESH("lan.refresh"), SCAN("lan.scan"),
    SERVER("lan.listen"), LAN("lan.connect"), LAN_RETRY("lan.retry"), LAN_LOST("lan.disconnect"),
    LAN_HANDSHAKE("lan.handshake"), LAN_REJECT("lan.reject"), NETWORK_CHANGE("lan.network"),
    TAIL("tailnet.connect"), TAIL_RETRY("tailnet.retry"), TAIL_LOST("tailnet.disconnect"),
    PAIR("pair.join"), INVITE("pair.invite"), RECONNECT("pair.reconnect"), REVOKE("pair.revoke"),
    SEND("transfer.send"), RECEIVE("transfer.receive"), CLIPBOARD("transfer.clipboard"),
    SEND_CHANNEL("transfer.channel"), SEND_TIMEOUT("transfer.timeout"), RECEIPT("transfer.receipt"),
    SHARE_LOAD("folder.browse"), SHARE_WRITE("folder.write"), SHARE_DENIED("folder.denied"),
    HISTORY_READ("history.read"), HISTORY_WRITE("history.write"), TRAY_READ("tray.read"),
    TRAY_CLEAN("tray.cleanup"), TRAY_IMPORT("tray.import")
}

internal enum class LanStage {
    BLE, BLE_RETURN, QR, FAST, QUIET, NO_TICKET, TICKET, SESSION, NETWORK, PEER, POLICY, CANDIDATES, IDENTITY, RACE,
    SELECT, BIND, TCP, TLS, PIN, AUTHORIZE, HELLO, ACK, CLOSE, SCOPE, CAPACITY, CALLBACK, CONTROL, INBOX,
    INTERFACE, HEALTH, RESUME, MANUAL, VPN, RECHECK, UDP_OPEN, UDP_SELECT, UDP_BIND, UDP_RECEIVE, UDP_REPLY, UDP_NOTIFY, UDP_PAIR, UDP_PHONE,
    UDP_PAIR_SELECT, UDP_PAIR_BIND, UDP_PAIR_SEND, UDP_PAIR_RECEIVE,
    MDNS_REGISTER, MDNS_UNREGISTER, MDNS_BROWSE, MDNS_RESOLVE, APPROVAL, CHANNEL, HELPER, PAYLOAD, PUBLISH,
    RECEIPT, QUERY, DIAL, WRITE, READ, AUTHENTICATE, WAIT_RECEIVER, OFFER, LISTEN, EXIT,
    STREAM_HEADER, FIRST_RANGE, FIRST_READ, PLAYER_SOURCE, PREPARED, SURFACE_BOUND, FIRST_FRAME
}

internal enum class PreviewSample {
    THUMBNAIL_BATCH, PREVIEW_BATCH, DETAIL_BATCH, THUMBNAIL_HIT, PREVIEW_HIT, PREVIEW_PENDING, PREVIEW_MISS
}

internal enum class LogLevel { INFO, WARN, ERROR }
internal enum class LogStatus { START, OK, FAILED, WARNING, RETRY, CANCELLED, DENIED, PARTIAL, EXPIRED }

internal data class DiagnosticEnvironment(
    val language: String, val auto: Boolean, val enhanced: Boolean, val maintainPhones: Boolean,
    val temporary: Boolean, val ble: Boolean
) {
    fun json() = JSONObject().apply {
        put("App", BuildConfig.VERSION_NAME)
        put("OS", "android")
        put("VersionCode", BuildConfig.VERSION_CODE)
        put("BuildType", BuildConfig.BUILD_TYPE)
        if (BuildConfig.REVISION.isNotEmpty()) put("Commit", BuildConfig.REVISION)
        System.getProperty("java.vm.version")?.takeIf { runtime.matches(it) }?.let { put("Runtime", it) }
        put("SystemAPI", Build.VERSION.SDK_INT)
        put("Arch", Build.SUPPORTED_ABIS.firstOrNull()?.takeIf { it in architectures } ?: "other")
        put("Language", language)
        put("Protocol", 1)
        put("Restore", auto)
        put("Enhanced", enhanced)
        put("MaintainPhones", maintainPhones)
        put("Temporary", temporary)
        put("Bluetooth", ble)
    }

    companion object {
        private val architectures = setOf("armeabi-v7a", "arm64-v8a", "x86", "x86_64", "riscv64", "other")
        private val version = Regex("""[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}""")
        private val runtime = Regex("""[0-9]{1,3}(?:[.][0-9]{1,4}){0,3}""")
        private val revision = Regex("[0-9a-f]{12}")
        private val build = setOf("VersionCode", "Commit", "BuildType", "Runtime")
        private val flags = setOf("Restore", "Enhanced", "MaintainPhones", "Temporary", "Bluetooth")
        private val fields = flags + setOf("App", "OS", "SystemAPI", "Arch", "Language", "Protocol")

        fun valid(value: JSONObject): Boolean =
            value.keys().asSequence().toSet() - build == fields &&
                (!value.has("VersionCode") || value.get("VersionCode") is Int) &&
                (!value.has("Commit") || revision.matches(value.getString("Commit"))) &&
                (!value.has("BuildType") || value.getString("BuildType") in setOf("debug", "release")) &&
                (!value.has("Runtime") || runtime.matches(value.getString("Runtime"))) &&
                version.matches(value.getString("App")) && value.getString("OS") == "android" &&
                value.getString("Language") in setOf("zh-CN", "en", "unknown") &&
                value.getString("Arch") in architectures && value.get("SystemAPI") is Int && value.getInt("SystemAPI") in 1..999 &&
                value.get("Protocol") == 1 && flags.all { value.get(it) is Boolean }
    }
}

internal data class LogFault(val causes: List<String>, val frames: List<String>) {
    companion object {
        private val throwableName = Regex("""[A-Za-z][A-Za-z0-9_]{0,48}(?:Exception|Error)""")
        private val numericCode = Regex("""(?:errno|offer|directory)_[0-9]{1,8}""")
        private val frameName = Regex("""[A-Za-z][A-Za-z0-9_]{0,60}\.(?:kt|java):[0-9]{1,7}:[A-Za-z][A-Za-z0-9_]{0,60}""")
        private val pairCodes = PairProblem.entries.flatMap { listOf("pair_${it.name}", "v4_${it.name}", "v6_${it.name}") }.toSet()
        private val tailCodes = mapOf(R.string.no_network to "TailNoNetwork", R.string.check_vpn to "TailNoVpn",
            R.string.tail_mobile_blocked to "TailMobileBlocked", R.string.no_tail_address to "TailNoAddress")
        private val known = setOf("Throwable", "FolderInvalidated", "FolderUnavailable", "ReceiptMissing",
            "TailUnavailable", "ClipboardDenied", "StorageFull", "vpn_restricted", "vpn_unrestricted", "source_changed",
            "insufficient_space", "saf_open_failed", "saf_publish_uncertain", "clipboard_busy", "clipboard_invalid", "clipboard_failed") + tailCodes.values

        fun validCause(value: String) = value in known || value in pairCodes ||
            numericCode.matches(value) || throwableName.matches(value)

        fun validFrame(value: String) = frameName.matches(value)

        private fun cause(e: Throwable): String = when (e) {
            is PairFailure -> "pair_" + e.problem.name
            is OfferDeclined -> "offer_" + e.code
            is ErrnoException -> "errno_" + e.errno
            is DirectoryUnavailable -> "directory_" + e.status
            is FolderError -> if (e.invalidated) "FolderInvalidated" else "FolderUnavailable"
            is MissingReceipt -> "ReceiptMissing"
            is TailConnectionFailure -> tailCodes[e.reason] ?: "TailUnavailable"
            is SourceChanged -> "source_changed"
            is DownloadSpace -> "insufficient_space"
            is SafInboxError -> if (e.publishing) "saf_publish_uncertain" else "saf_open_failed"
            is ClipboardFailure -> when (e.reason) {
                R.string.clipboard_image_busy -> "clipboard_busy"
                R.string.clipboard_image_invalid -> "clipboard_invalid"
                R.string.clipboard_failed -> "clipboard_failed"
                else -> "ClipboardDenied"
            }
            is TraySpaceError -> "StorageFull"
            else -> e.javaClass.simpleName.takeIf { throwableName.matches(it) } ?: "Throwable"
        }

        private fun site(element: StackTraceElement): String? {
            val source = when {
                element.fileName == "SourceFile" || element.fileName == null ->
                    element.className.substringAfterLast('.').substringBefore('$') + ".kt"
                element.className.startsWith("com.flitkin.bridge.") -> element.fileName
                else -> null
            } ?: return null
            val method = element.methodName.substringBefore('$').substringBefore('-')
            return "$source:${element.lineNumber}:$method".takeIf(::validFrame)
        }

        fun codes(error: Throwable): List<String> = try {
            generateSequence(error) { it.cause }.take(8).flatMap {
                if (it is PairRoutesFailed) listOf("v4_${it.v4.name}", "v6_${it.v6.name}",
                    if (it.restricted) "vpn_restricted" else "vpn_unrestricted")
                else listOf(cause(it).takeIf(::validCause) ?: "Throwable")
            }.take(8).toList()
        } catch (_: Throwable) { listOf("Throwable") }

        fun from(error: Throwable, fatal: Boolean = false, codes: List<String> = codes(error)): LogFault = try {
            val chain = generateSequence(error) { it.cause }.take(8)
            val frames = chain.asSequence().flatMap { it.stackTrace.asSequence().take(48) }
                .mapNotNull(::site).distinct().take(if (fatal) 16 else 3).toList()
            LogFault(codes, frames)
        } catch (_: Throwable) {
            LogFault(listOf("Throwable"), emptyList())
        }
    }
}

internal data class DiagnosticRecord(
    val session: Int, val event: LogEvent, val level: LogLevel, val status: LogStatus,
    val time: Long = System.currentTimeMillis(), val task: Int = 0, val count: Int = 0,
    val bytes: Long = 0, val elapsed: Long = 0, val fault: LogFault? = null,
    val environment: DiagnosticEnvironment? = null, val suppressed: Long = 0,
    val stage: LanStage? = null, val family: Int = 0, val attempt: Int = 0, val attempts: Int? = null,
    val reason: String? = null, val published: Boolean? = null, val systemCode: Int? = null, val timeoutMs: Int = 0,
    val seq: Long = 0, val peerRef: Int = 0, val health: Map<String, Long>? = null
) {
    fun json() = JSONObject().apply {
        put("Schema", 1)
        put("UTC", Instant.ofEpochMilli(time).toString())
        put("Level", level.name)
        put("Role", "android")
        put("Session", session)
        put("Event", event.key)
        put("Status", if (status == LogStatus.START) "begin" else status.name.lowercase())
        if (seq > 0) put("Seq", seq)
        if (peerRef > 0) put("PeerRef", peerRef)
        reason?.let { put("Reason", it) }
        published?.let { put("Published", it) }
        systemCode?.let { put("SystemCode", it) }
        if (timeoutMs > 0) put(if (reason == "retry") "RetryMS" else "TimeoutMS", timeoutMs)
        health?.let { values ->
            val counters = JSONObject(values)
            if (values.containsKey("Rotated")) counters.put("Rotated", values.getValue("Rotated") != 0L)
            put("Health", counters)
        }
        if (task != 0) put("Task", task)
        if (count > 0) put("Count", count)
        if (bytes > 0 && event != LogEvent.CLIPBOARD && event != LogEvent.CLIP_CHANNEL) put("Bytes", bytes)
        if (elapsed > 0 || stage != null && status != LogStatus.START && task != 0) put("ElapsedMS", elapsed)
        stage?.let { put("Stage", it.name.lowercase()) }
        if (family != 0) put("Family", family)
        if (attempt != 0) put("Attempt", attempt)
        attempts?.let { put("Attempts", it) }
        if (suppressed > 0) put("Suppressed", suppressed)
        fault?.let { put("Cause", JSONArray(it.causes)); put("Frames", JSONArray(it.frames)) }
        environment?.let { put("Environment", it.json()) }
    }

    companion object {
        private val previewReasons = PreviewSample.entries.map { it.name.lowercase() }.toSet()
        private val reasons = setOf("peer_offline", "pairing_expired", "route_changed", "service_unavailable", "receive_timeout",
            "send_timeout", "approval_disconnected", "approval_protocol", "channel_failed", "mdns_failed", "listener_failed",
            "service_failed", "receiver_busy", "approval_timeout", "user_stop", "idle_timeout", "retry", "read_failed", "receipt_missing", "receipt_recovered", "receipt_failed",
            "source_changed", "expired", "declined", "auth_failed", "transfer_failed", "completed", "skipped", "probe_failed",
            "discovery_failed", "ble_unsupported", "disabled_by_user", "ble_denied", "radio_unavailable", "vpn_restricted",
            "ipv6_no_default_route", "ipv6_route_restored", "wifi_changed", "wifi_lost", "vpn_active", "vpn_inactive",
            "low_memory", "anr", "native_crash", "crash", "excessive_resources", "initialization_failure")
        private val counters = setOf("WriteFailures", "QueueDropped", "RateLimited", "InvalidRecords", "InvalidLines",
            "SkippedFiles", "Exported", "CoverageHours")
        private val numbers = setOf("Session", "Task", "Count", "Bytes", "ElapsedMS", "Suppressed", "Seq", "PeerRef",
            "SystemCode", "TimeoutMS", "RetryMS", "SizeBucket")
        private val fields = numbers + setOf("Schema", "UTC", "Role", "Event", "Level", "Status", "Cause", "Frames", "Environment",
            "Stage", "Family", "Attempt", "Attempts", "Reason", "Published", "Health")
        private fun validHealth(value: JSONObject) = value.keys().asSequence().all {
            if (it == "Rotated") value.get(it) is Boolean
            else it in counters && (value.get(it) is Int || value.get(it) is Long) && value.getLong(it) >= 0
        }
        private val stages = LanStage.entries.map { it.name.lowercase() }.toSet()
        private fun validLan(v: JSONObject): Boolean {
            if (v.has("Stage") && v.getString("Stage") !in stages) return false
            if (v.has("Family") && v.get("Family") != 4 && v.get("Family") != 6) return false
            if (v.has("Attempts") && (v.getString("Event") != LogEvent.RECONNECT.key ||
                    v.get("Attempts") !is Int || v.getInt("Attempts") !in 0..8)) return false
            return when (v.getString("Event")) {
                LogEvent.LAN_ATTEMPT.key -> v.has("Stage") && v.has("Family") && v.has("Task") &&
                    v.get("Attempt") is Int && v.getInt("Attempt") in 1..8
                LogEvent.LAN_INBOUND.key -> v.has("Stage") && v.has("Family") && !v.has("Attempt")
                LogEvent.SERVER.key -> !v.has("Attempt") && (!v.has("Family") || v.getString("Stage") == "bind")
                LogEvent.RECONNECT.key, LogEvent.SCAN.key, LogEvent.DISCOVERY.key, LogEvent.SERVICE_NETWORK.key,
                LogEvent.SERVICE_STOP.key, LogEvent.CLIP_CHANNEL.key, LogEvent.CLIPBOARD.key, LogEvent.ONESHOT_SEND.key,
                LogEvent.ONESHOT_RECEIVE.key, LogEvent.STREAM.key, LogEvent.SEND.key, LogEvent.RECEIVE.key,
                LogEvent.SEND_CHANNEL.key, LogEvent.SEND_TIMEOUT.key, LogEvent.RECEIPT.key, LogEvent.DOWNLOAD.key, LogEvent.UPLOAD.key -> !v.has("Attempt") && !v.has("Family")
                else -> !v.has("Stage") && !v.has("Family") && !v.has("Attempt")
            }
        }
        private val keys = LogEvent.entries.map { it.key }.toSet()
        private val levels = LogLevel.entries.map { it.name }.toSet()
        private val statuses = LogStatus.entries.map { it.name.lowercase() }.toSet() + "begin"

        private fun validItems(value: JSONObject, key: String, max: Int, valid: (String) -> Boolean): Boolean {
            if (!value.has(key)) return true
            val items = value.getJSONArray(key)
            return items.length() <= max && (0 until items.length()).all { valid(items.getString(it)) }
        }

        fun forExport(line: String, now: Long): String? = parse(line, now)?.toString()

        fun parse(line: String, now: Long, expired: (JSONObject) -> Unit = {}): JSONObject? = try {
            val v = JSONObject(line)
            val at = Instant.parse(v.getString("UTC"))
            val recent = now - 7L * 24 * 60 * 60 * 1000
            if (v.keys().asSequence().all { it in fields } && v.get("Schema") == 1 &&
                (!v.has("Reason") || v.getString("Reason") in reasons ||
                    v.getString("Event") == LogEvent.PREVIEW.key && v.getString("Reason") in previewReasons) &&
                (!v.has("Published") || v.get("Published") is Boolean) &&
                (!v.has("SizeBucket") || v.getLong("SizeBucket") > 0 && java.lang.Long.bitCount(v.getLong("SizeBucket")) == 1) &&
                (!v.has("Health") || validHealth(v.getJSONObject("Health"))) &&
                v.getString("Role") == "android" && v.getString("Event") in keys &&
                v.getString("Level") in levels && v.getString("Status") in statuses &&
                v.has("Session") && validLan(v) && numbers.all { !v.has(it) || v.get(it) is Int || v.get(it) is Long } &&
                at.toEpochMilli() <= now + 60_000L &&
                validItems(v, "Cause", 8, LogFault::validCause) && validItems(v, "Frames", 16, LogFault::validFrame) &&
                (!v.has("Environment") || DiagnosticEnvironment.valid(v.getJSONObject("Environment")))) {
                val size = v.optLong("Bytes")
                v.remove("Bytes")
                if (v.getString("Event") in setOf(LogEvent.CLIPBOARD.key, LogEvent.CLIP_CHANNEL.key)) {
                    v.remove("SizeBucket")
                    v.remove("Count")
                } else if (size in 1..(1L shl 62)) {
                    v.put("SizeBucket", if (size == 1L) 1L else java.lang.Long.highestOneBit(size - 1) shl 1)
                }
                if (v.getString("Status") == "start") v.put("Status", "begin")
                v.put("UTC", Instant.ofEpochSecond(at.epochSecond).toString())
                if (at.toEpochMilli() < recent) { expired(v); null } else v
            } else null
        } catch (_: Exception) {
            null
        } catch (_: StackOverflowError) {
            null
        }
    }
}
