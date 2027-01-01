package com.flitkin.bridge

import androidx.annotation.DrawableRes
import androidx.annotation.StringRes
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties

internal fun shouldShowWelcome(
    welcomeDone: Boolean,
    identityReady: Boolean?,
    hasDevices: Boolean,
    bridgeEnabled: Boolean,
    transferRequests: Int,
    hasActiveOverlay: Boolean
): Boolean = !welcomeDone && identityReady == true && !hasDevices &&
    !bridgeEnabled && transferRequests == 0 && !hasActiveOverlay

@Composable
internal fun WelcomeDialog(
    firstRun: Boolean,
    bridgeEnabled: Boolean,
    bridgeBusy: Boolean,
    permitted: Boolean,
    unrestricted: Boolean,
    onBattery: () -> Unit,
    onEnable: () -> Unit,
    onDismiss: () -> Unit,
    onOneShot: (() -> Unit)? = null,
    onHelp: (() -> Unit)? = null
) {
    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(
            dismissOnClickOutside = false,
            usePlatformDefaultWidth = false,
            decorFitsSystemWindows = false
        )
    ) {
        FullScreenBars()
        WelcomeContent(firstRun, bridgeEnabled, bridgeBusy, permitted, unrestricted, onBattery,
            onEnable, onDismiss, onOneShot, onHelp)
    }
}

@Composable
internal fun WelcomeContent(
    firstRun: Boolean,
    bridgeEnabled: Boolean,
    bridgeBusy: Boolean,
    permitted: Boolean,
    unrestricted: Boolean,
    onBattery: () -> Unit,
    onEnable: () -> Unit,
    onDismiss: () -> Unit,
    onOneShot: (() -> Unit)? = null,
    onHelp: (() -> Unit)? = null
) {
    val colors = MaterialTheme.colorScheme
    val badges = bridgeBadges
    val scroll = rememberScrollState()
    val neutral = BadgeColors(colors.primary, colors.surfaceContainer)
    val folder = BadgeColors(folderColor, folderContainerColor)
    Surface(Modifier.fillMaxSize(), color = colors.background, contentColor = colors.onBackground) {
        Box(Modifier.fillMaxSize().safeDrawingPadding(), contentAlignment = Alignment.TopCenter) {
            Column(Modifier.widthIn(max = pageWidth).fillMaxSize()) {
                Column(
                    Modifier.weight(1f).fillMaxWidth().verticalScroll(scroll)
                        .padding(horizontal = 16.dp).padding(top = 14.dp, bottom = 12.dp),
                    verticalArrangement = Arrangement.spacedBy(12.dp)
                ) {
                    Surface(
                        Modifier.fillMaxWidth(),
                        shape = RoundedCornerShape(24.dp),
                        color = colors.surface,
                        border = BorderStroke(0.75.dp, colors.outlineVariant.copy(alpha = 0.65f))
                    ) {
                        Column(
                            Modifier.fillMaxWidth().padding(horizontal = 20.dp, vertical = if (showRowIcons) 20.dp else 16.dp),
                            horizontalAlignment = Alignment.CenterHorizontally
                        ) {
                            if (showRowIcons) PairDevicesIllustration()
                            Text(
                                tr(R.string.welcome_title),
                                Modifier.padding(top = if (showRowIcons) 12.dp else 0.dp).semantics { heading() },
                                style = MaterialTheme.typography.headlineSmall.copy(lineBreak = LineBreak.Heading),
                                fontWeight = FontWeight.Bold,
                                textAlign = TextAlign.Center,
                                color = colors.onSurface
                            )
                            Text(
                                tr(R.string.welcome_summary),
                                Modifier.widthIn(max = 336.dp).padding(top = 6.dp),
                                style = MaterialTheme.typography.bodyMedium.copy(lineBreak = LineBreak.Heading),
                                textAlign = TextAlign.Center,
                                color = colors.onSurfaceVariant
                            )
                        }
                    }

                    WelcomeGroup {
                        WelcomeTipRow(R.drawable.ic_wifi, badges.running,
                            R.string.welcome_tip_pair_title, R.string.welcome_tip_pair_body, first = true)
                        WelcomeTipRow(R.drawable.ic_qr, neutral,
                            R.string.welcome_tip_oneshot_title, R.string.welcome_tip_oneshot_body)
                        WelcomeTipRow(R.drawable.ic_devices, badges.sent,
                            R.string.welcome_tip_trust_title, R.string.welcome_tip_trust_body)
                        if (!unrestricted) {
                            WelcomeTipRow(R.drawable.ic_battery, badges.received,
                                R.string.welcome_tip_battery_title, R.string.welcome_tip_battery_body) {
                                TextButton(onClick = onBattery, modifier = Modifier.heightIn(min = 48.dp)) {
                                    Text(tr(R.string.welcome_battery_action), textAlign = TextAlign.Center)
                                }
                            }
                        } else if (!firstRun) {
                            WelcomeTipRow(R.drawable.ic_battery, badges.received,
                                R.string.welcome_tip_battery_title, R.string.battery_unrestricted)
                        }
                    }
                    if (!firstRun) {
                        WelcomeGroup {
                            WelcomeTipRow(R.drawable.ic_send, badges.sent,
                                R.string.welcome_tip_send_title, R.string.welcome_tip_send_body, first = true)
                            WelcomeTipRow(R.drawable.ic_download, badges.received,
                                R.string.help_downloads, R.string.help_downloads_location)
                            WelcomeTipRow(R.drawable.ic_folder, folder,
                                R.string.welcome_tip_access_title, R.string.welcome_tip_access_body)
                        }
                        WelcomeGroup {
                            WelcomeTipRow(R.drawable.ic_wifi, neutral,
                                R.string.welcome_tip_bluetooth_title, R.string.welcome_tip_bluetooth_body, first = true)
                            WelcomeTipRow(R.drawable.ic_link, badges.running,
                                R.string.welcome_tip_remote_title, R.string.welcome_tip_remote_body)
                            WelcomeTipRow(R.drawable.ic_tile_bridge, badges.received,
                                R.string.welcome_tip_mode_title, R.string.welcome_tip_mode_body)
                        }
                        if (onHelp != null) {
                            TextButton(onClick = onHelp, modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) {
                                Text(tr(R.string.welcome_help), textAlign = TextAlign.Center)
                            }
                        }
                    }
                }

                Column(Modifier.fillMaxWidth()) {
                    if (scroll.canScrollForward) HorizontalDivider(color = colors.outlineVariant)
                    Column(
                        Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(top = 10.dp, bottom = 14.dp),
                        verticalArrangement = Arrangement.spacedBy(4.dp)
                    ) {
                        if (firstRun) {
                            if (!bridgeEnabled) {
                                Text(
                                    tr(if (permitted) R.string.welcome_enable_hint else R.string.welcome_lan_hint),
                                    Modifier.fillMaxWidth().padding(bottom = 4.dp),
                                    style = MaterialTheme.typography.bodySmall,
                                    color = colors.onSurfaceVariant,
                                    textAlign = TextAlign.Center
                                )
                            }
                            val primaryLabel = when {
                                bridgeEnabled -> tr(R.string.welcome_start)
                                permitted -> tr(R.string.enable_bridge)
                                else -> tr(R.string.allow_lan)
                            }
                            Button(
                                onClick = if (bridgeEnabled) onDismiss else onEnable,
                                enabled = bridgeEnabled || !bridgeBusy,
                                shape = RoundedCornerShape(16.dp),
                                modifier = Modifier.fillMaxWidth().heightIn(min = 52.dp)
                            ) {
                                Text(primaryLabel, textAlign = TextAlign.Center, fontWeight = FontWeight.SemiBold)
                            }
                            if (onOneShot != null) {
                                OutlinedButton(
                                    onClick = onOneShot,
                                    shape = RoundedCornerShape(16.dp),
                                    modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)
                                ) { Text(tr(R.string.shot_title), textAlign = TextAlign.Center) }
                            }
                            if (!bridgeEnabled) {
                                TextButton(
                                    onClick = onDismiss,
                                    shape = RoundedCornerShape(14.dp),
                                    modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)
                                ) {
                                    Text(tr(R.string.welcome_explore), textAlign = TextAlign.Center)
                                }
                            }
                        } else {
                            Button(
                                onClick = onDismiss,
                                shape = RoundedCornerShape(16.dp),
                                modifier = Modifier.fillMaxWidth().heightIn(min = 52.dp)
                            ) {
                                Text(tr(R.string.got_it), textAlign = TextAlign.Center, fontWeight = FontWeight.SemiBold)
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun WelcomeGroup(content: @Composable ColumnScope.() -> Unit) {
    val colors = MaterialTheme.colorScheme
    Surface(
        Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(20.dp),
        color = colors.surface,
        border = BorderStroke(0.75.dp, colors.outlineVariant.copy(alpha = 0.65f))
    ) {
        Column(Modifier.fillMaxWidth().padding(vertical = 4.dp), content = content)
    }
}

@Composable
private fun WelcomeTipRow(
    @DrawableRes icon: Int, badge: BadgeColors, @StringRes title: Int, @StringRes body: Int,
    first: Boolean = false, action: (@Composable () -> Unit)? = null
) {
    val colors = MaterialTheme.colorScheme
    if (!first) {
        val start = if (showRowIcons) 14.dp + leadingWidth else 14.dp
        HorizontalDivider(Modifier.padding(start = start, end = 16.dp), color = colors.outlineVariant)
    }
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 12.dp),
        verticalAlignment = Alignment.Top
    ) {
        if (showRowIcons) {
            Box(Modifier.padding(top = 2.dp)) {
                LeadingBadge(icon, badge.icon, rowIconSize, container = badge.container)
            }
        }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Text(
                tr(title),
                style = MaterialTheme.typography.titleSmall.copy(
                    fontSize = 15.sp,
                    lineHeight = 20.sp,
                    lineBreak = LineBreak.Heading
                ),
                fontWeight = FontWeight.SemiBold,
                color = colors.onSurface
            )
            Text(
                tr(body),
                style = MaterialTheme.typography.bodySmall.copy(
                    fontSize = 13.sp,
                    lineHeight = 18.sp,
                    letterSpacing = 0.sp,
                    lineBreak = LineBreak.Paragraph
                ),
                color = colors.onSurfaceVariant
            )
            action?.invoke()
        }
    }
}
