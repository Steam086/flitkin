package com.flitkin.bridge

import org.json.JSONArray

// Resource IDs can change between builds. Persist only known failure codes,
// counts and nested reasons, never rendered text or arbitrary message arguments.
private val reasons = mapOf(
    "unconfirmed" to R.string.delivery_unconfirmed,
    "cancelled" to R.string.cancelled,
    "skipped" to R.string.skipped,
    "stopped" to R.string.send_stopped,
    "timeout" to R.string.send_timeout,
    "receive_timeout" to R.string.receive_timeout,
    "approval_timeout" to R.string.approval_timeout,
    "busy" to R.string.recipient_busy,
    "declined" to R.string.recipient_declined,
    "offline" to R.string.peer_offline,
    "expired" to R.string.pairing_expired,
    "disconnected" to R.string.lan_disconnected,
    "connect_timeout" to R.string.connect_timeout,
    "identity" to R.string.identity_not_verified,
    "connection" to R.string.check_peer_connection,
    "wifi" to R.string.check_other_wifi,
    "desktop" to R.string.check_desktop,
    "restart" to R.string.restart_bridge,
    "vpn" to R.string.check_vpn,
    "mobile_blocked" to R.string.tail_mobile_blocked,
    "no_network" to R.string.no_network,
    "no_tail_address" to R.string.no_tail_address,
    "tail_secure" to R.string.tail_secure_failed,
    "magicdns" to R.string.check_magicdns,
    "tray_changed" to R.string.tray_file_changed,
    "local_file" to R.string.choose_local_file,
    "size_limit" to R.string.file_size_limit,
    "name_limit" to R.string.shorten_filename,
    "send_failed" to R.string.send_failed,
    "source_changed" to R.string.source_changed,
    "resume_mismatch" to R.string.resume_mismatch,
    "verify" to R.string.verify_delivery,
    "confirmed_count" to R.string.confirmed_count,
    "stopped_count" to R.string.stopped_count,
    "stopped_verify" to R.string.stopped_verify,
    "unconfirmed_save" to R.string.unconfirmed_save,
    "history_incomplete" to R.string.history_incomplete,
    "tray_incomplete" to R.string.tray_incomplete
)

private val codes = reasons.entries.associate { (code, id) -> id to code }

internal fun storeSendReason(message: UiMessage?): String {
    fun encode(value: UiMessage?): JSONArray {
        if (value !is StringMessage) return JSONArray().put("unconfirmed")
        val code = codes[value.id] ?: return JSONArray().put("unconfirmed")
        val data = JSONArray().put(code)
        for (arg in value.args) when (arg) {
            is Int -> data.put(arg)
            is UiMessage -> data.put(encode(arg))
            else -> return JSONArray().put("unconfirmed")
        }
        return data
    }
    return encode(message).toString()
}

internal fun displaySendReason(row: IncompleteSend): String {
    var hasCount = false
    fun render(data: JSONArray, depth: Int): String {
        require(depth < 8 && data.length() in 1..4)
        val id = reasons.getValue(data.getString(0))
        val args = Array<Any>(data.length() - 1) { i ->
            data.optJSONArray(i + 1)?.let { render(it, depth + 1) } ?: data.getInt(i + 1)
        }
        if (id == R.string.confirmed_count || id == R.string.stopped_count) hasCount = true
        return tr(id, *args)
    }
    val detail = try {
        render(JSONArray(row.storedReason), 0)
    } catch (_: Exception) {
        hasCount = false
        tr(R.string.delivery_unconfirmed)
    }
    return if (hasCount) detail else tr(R.string.confirmed_count, row.confirmed, row.total, detail)
}
