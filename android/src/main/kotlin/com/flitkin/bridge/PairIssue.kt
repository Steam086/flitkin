package com.flitkin.bridge

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import java.net.SocketTimeoutException
import java.security.cert.CertificateException
import java.security.cert.CertificateNotYetValidException
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale
import javax.net.ssl.SSLHandshakeException
import javax.net.ssl.SSLPeerUnverifiedException

internal enum class PairRetry(@param:androidx.annotation.StringRes private val labelId: Int, val icon: Int) {
    SCAN(R.string.scan_again, R.drawable.ic_scan),
    PHOTO(R.string.choose_another_photo, R.drawable.ic_photo),
    MANUAL(R.string.reenter, R.drawable.ic_edit),
    NEARBY(R.string.search_again_action, R.drawable.ic_devices),
    INVITE(R.string.regenerate, R.drawable.ic_qr);

    val label get() = tr(labelId)
}

internal class PairIssue(
    private val heading: UiMessage,
    private val explanation: UiMessage,
    val retry: PairRetry,
    private val guidance: UiMessage? = null
) {
    val title get() = heading.render()
    val detail get() = explanation.render()
    val tip get() = guidance?.render()
}

private fun PairProblem.routeReason(v6: Boolean, prefix: Int = 47) = when (this) {
    PairProblem.NO_IPV6, PairProblem.WIFI -> msg(R.string.not_ready)
    PairProblem.HOTSPOT -> msg(R.string.not_applicable)
    PairProblem.SUBNET -> if (v6) msg(R.string.prefix_mismatch, prefix) else msg(R.string.different_subnet)
    PairProblem.SELF -> msg(R.string.self_address)
    PairProblem.BIND -> msg(R.string.local_address_unavailable)
    PairProblem.TIMEOUT -> msg(R.string.timeout)
    PairProblem.REFUSED -> msg(R.string.connection_refused)
    PairProblem.UNREACHABLE -> msg(R.string.unreachable)
    else -> msg(R.string.connection_failed)
}

internal fun Pairing.issue(error: Throwable, hasIPv6: Boolean, approved: Boolean): PairIssue {
    val retry = when {
        nearby -> PairRetry.NEARBY
        manual -> PairRetry.MANUAL
        camera -> PairRetry.SCAN
        else -> PairRetry.PHOTO
    }
    val vpn = msg(R.string.check_vpn_lan)
    if (error is PairRoutesFailed) {
        val reasons = msg(R.string.route_reasons, error.v4.routeReason(false), error.v6.routeReason(true, ipv6Prefix))
        val advice = when {
            error.restricted -> vpn
            error.v4 == PairProblem.SUBNET && error.v6 == PairProblem.SUBNET -> msg(R.string.use_same_hotspot)
            else -> msg(R.string.check_network_hotspot)
        }
        if (!manual && !mobile && error.v6 == PairProblem.SUBNET && !error.restricted) {
            val attempt = if (error.v4 == PairProblem.SUBNET)
                msg(R.string.sentence_pair, reasons, msg(R.string.no_attempt)) else reasons
            return PairIssue(msg(R.string.cannot_connect_computer), msg(R.string.sentence_pair, attempt, msg(R.string.use_nearby)), PairRetry.NEARBY)
        }
        val title = if (nearby && ipv6Prefix == 46) msg(R.string.bluetooth_only) else msg(R.string.cannot_connect_computer)
        return PairIssue(title, msg(R.string.sentence_pair, reasons, advice), retry, if (error.restricted) msg(R.string.wifi_binding_limited) else null)
    }
    val other = if (mobile) msg(R.string.other_phone) else msg(R.string.pair_computer)
    val action = when {
        nearby -> msg(R.string.nearby_again)
        manual -> msg(R.string.reenter_details)
        camera -> msg(R.string.scan_new)
        else -> msg(R.string.select_new_qr)
    }
    val refresh = when {
        nearby -> msg(R.string.refresh_nearby, action)
        mobile -> msg(R.string.refresh_phone, action)
        else -> msg(R.string.refresh_invite, action)
    }
    val reverseRetry = if (dual) {
        val otherFamily = if (ipv6) "IPv4" else "IPv6"
        if (nearby) msg(R.string.choose_family, otherFamily)
        else msg(R.string.switch_family, otherFamily, action)
    } else refresh
    val alternate = when {
        mobile || dual -> null
        ipv6 -> msg(R.string.pair_ipv4)
        hasIPv6 -> msg(R.string.try_ipv6)
        else -> null
    }
    val switch = if (bluetooth) msg(R.string.bluetooth_needs_lan)
        else if (nearby) msg(R.string.check_lan)
        else if (alternate != null) msg(R.string.switch_address, action)
        else msg(R.string.use_wifi)
    fun connection(title: UiMessage, detail: UiMessage, tip: UiMessage? = null): PairIssue {
        if (!vpnRestricted) return PairIssue(title, detail, retry, tip)
        val advice = if (tip != null) {
            val family = if (ipv6) "IPv4" else "IPv6"
            if (nearby) msg(R.string.vpn_or_family, family)
            else msg(R.string.family_or_vpn, family)
        } else msg(R.string.sentence_pair, vpn, detail)
        return PairIssue(title, advice, retry, msg(R.string.wifi_binding_limited))
    }

    val future = error.boundedCauses().filterIsInstance<CertificateNotYetValidException>().firstOrNull()
    return when ((error as? PairFailure)?.problem) {
        PairProblem.WIFI -> PairIssue(msg(R.string.wifi_not_ready), msg(R.string.missing_network), retry)
        PairProblem.HOTSPOT -> PairIssue(msg(R.string.hotspot_mismatch), msg(R.string.pair_hotspot, other), retry)
        PairProblem.NO_IPV6 -> PairIssue(msg(R.string.ipv6_not_ready), msg(R.string.ipv6_not_ready_hint, switch), retry, alternate)
        PairProblem.SELF -> PairIssue(msg(R.string.no_self_pair), msg(R.string.choose_other_device), retry)
        PairProblem.SUBNET -> if (ipv6) {
            val rule = when {
                bluetooth -> msg(R.string.ble_prefix)
                manual -> msg(R.string.manual_prefix)
                else -> msg(R.string.qr_prefix)
            }
            if (!manual && !mobile) PairIssue(msg(R.string.ipv6_mismatch),
                msg(R.string.try_nearby_prefix, rule),
                PairRetry.NEARBY, msg(R.string.try_nearby))
            else PairIssue(msg(R.string.ipv6_mismatch), msg(R.string.prefix_failed, rule, switch), retry, alternate)
        } else PairIssue(msg(R.string.ipv4_mismatch), msg(R.string.ipv4_failed, other, switch), retry, alternate)
        PairProblem.BIND -> PairIssue(msg(R.string.bind_failed), msg(R.string.bind_hint, protocol, other), retry)
        PairProblem.TIMEOUT -> connection(msg(R.string.protocol_timeout, protocol), switch, alternate)
        PairProblem.REFUSED -> connection(msg(R.string.protocol_refused, protocol), refresh)
        PairProblem.UNREACHABLE -> connection(msg(R.string.protocol_unreachable, protocol), switch, alternate)
        PairProblem.CONNECT -> connection(msg(R.string.protocol_failed, protocol), switch, alternate)
        PairProblem.REVERSE_TIMEOUT -> connection(msg(R.string.reverse_timeout, other),
            msg(R.string.reverse_timeout_hint, other, reverseRetry))
        PairProblem.REVERSE_REFUSED -> connection(msg(R.string.reverse_refused, other),
            msg(R.string.reverse_allow, reverseRetry))
        PairProblem.REVERSE_CONNECT -> connection(msg(R.string.reverse_failed, other),
            msg(R.string.reverse_check, reverseRetry))
        PairProblem.REVERSE_VERIFY -> PairIssue(msg(R.string.reverse_verify_failed), msg(R.string.reverse_verify_hint, other, refresh), retry)
        PairProblem.INVITATION -> if (nearby) PairIssue(msg(R.string.changed_invite), refresh, retry)
            else PairIssue(msg(R.string.invitation_unverified), msg(R.string.verify_missing, refresh), retry)
        PairProblem.EXPIRED -> PairIssue(msg(R.string.invite_expired), refresh, retry)
        PairProblem.CONFIRM_TIMEOUT -> PairIssue(msg(R.string.confirm_timeout), msg(R.string.confirm_timeout_hint, refresh), retry)
        PairProblem.NETWORK_CHANGED -> PairIssue(msg(R.string.network_changed_pair), msg(R.string.pair_not_saved, refresh), retry)
        PairProblem.SAVE_RECEIPT -> PairIssue(msg(R.string.no_save_receipt), msg(R.string.no_save_hint, other), retry)
        null -> when {
            approved -> PairIssue(if (error is SocketTimeoutException) msg(R.string.result_timeout) else msg(R.string.mutual_verify_failed),
                msg(R.string.verify_result, other, refresh), retry)
            future != null -> {
                val tip = (future as? PeerNotYetValidException)?.let {
                    val time = DateTimeFormatter.ofPattern("yyyy-MM-dd HH:mm:ss xxx", Locale.ROOT)
                        .withZone(ZoneId.systemDefault()).format(Instant.ofEpochMilli(it.validFrom))
                    msg(R.string.certificate_valid_from, time)
                }
                PairIssue(msg(R.string.certificate_not_yet_valid), msg(R.string.certificate_wait, refresh), retry, tip)
            }
            error is SSLPeerUnverifiedException || error.boundedCauses().any { it is CertificateException } ->
                PairIssue(msg(R.string.certificate_failed), msg(R.string.certificate_hint, refresh), retry)
            error is SSLHandshakeException -> PairIssue(msg(R.string.secure_connection_failed), msg(R.string.check_versions, refresh), retry)
            error is SocketTimeoutException -> PairIssue(msg(R.string.invitation_timeout), msg(R.string.invitation_timeout_hint, other, refresh), retry)
            nearby -> PairIssue(msg(R.string.pairing_code_unverified), msg(R.string.verify_id_code, refresh), retry)
            manual -> PairIssue(msg(R.string.pairing_code_unverified), msg(R.string.verify_manual_details), retry)
            else -> PairIssue(msg(R.string.pairing_incomplete), msg(R.string.enable_both, refresh), retry)
        }
    }
}

@Composable
internal fun PairIssueDialog(issue: PairIssue, canRetry: Boolean, dismiss: () -> Unit, retry: () -> Unit) {
    BridgeSheet(onDismiss = dismiss) {
        PairIssueContent(issue, canRetry, dismiss, retry)
    }
}

@Composable
internal fun PairIssueContent(issue: PairIssue, canRetry: Boolean, dismiss: () -> Unit, retry: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    Column(
        Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 22.dp).padding(bottom = 24.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            if (showRowIcons) RowBadge(R.drawable.ic_issue, colors.error, 40.dp, container = colors.error.copy(alpha = 0.1f))
            Box(Modifier.weight(1f)) { TaskSheetHeader(issue.title, dismiss) }
        }
        Column(
            Modifier.fillMaxWidth(),
            verticalArrangement = Arrangement.spacedBy(10.dp)
        ) {
            issue.tip?.let {
                Surface(shape = RoundedCornerShape(14.dp), color = colors.primaryContainer,
                    contentColor = colors.onPrimaryContainer) {
                    Text(it, Modifier.padding(horizontal = 12.dp, vertical = 8.dp),
                        style = MaterialTheme.typography.titleSmall)
                }
            }
            Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(16.dp), color = colors.surfaceContainer) {
                Text(issue.detail, Modifier.padding(14.dp), style = MaterialTheme.typography.bodyMedium,
                    color = colors.onSurfaceVariant)
            }
            if (!canRetry) BridgeSheetNotice(tr(R.string.retry_pair), error = true)
        }
        FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp, Alignment.End),
            verticalArrangement = Arrangement.spacedBy(8.dp)) {
            OutlinedButton(onClick = dismiss, shape = RoundedCornerShape(14.dp), modifier = Modifier.heightIn(min = 48.dp)) {
                Text(tr(R.string.close))
            }
            Button(onClick = retry, enabled = canRetry, shape = RoundedCornerShape(14.dp), modifier = Modifier.heightIn(min = 48.dp),
                contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp)) {
                if (showRowIcons) {
                    Icon(painterResource(issue.retry.icon), null, Modifier.size(ButtonDefaults.IconSize))
                    Spacer(Modifier.width(ButtonDefaults.IconSpacing))
                }
                Text(issue.retry.label, textAlign = TextAlign.Center)
            }
        }
    }
}
