package com.flitkin.bridge

import androidx.activity.compose.BackHandler
import androidx.annotation.DrawableRes
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.BiasAlignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.lerp
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.SecureFlagPolicy
import kotlinx.coroutines.launch

internal enum class BridgePage(@param:androidx.annotation.StringRes private val labelId: Int, @param:DrawableRes val icon: Int, @param:DrawableRes val activeIcon: Int) {
    Home(R.string.devices, R.drawable.ic_devices, R.drawable.ic_devices_active),
    Folders(R.string.shared, R.drawable.ic_folder, R.drawable.ic_folder),
    Tray(R.string.tray, R.drawable.ic_tray, R.drawable.ic_tray_active),
    History(R.string.history, R.drawable.ic_history, R.drawable.ic_history_active),
    Settings(R.string.settings, R.drawable.ic_settings, R.drawable.ic_settings_active);

    val label get() = tr(labelId)
}

internal val LocalDeviceOrder = staticCompositionLocalOf<MutableState<Map<String, Int>>?> { null }

@Composable
internal fun List<PeerStatus>.inHomeOrder(): List<PeerStatus> {
    val order = LocalDeviceOrder.current?.value.orEmpty()
    return remember(this, order) {
        if (order.isEmpty()) this else sortedBy { order[it.peer.pin] ?: Int.MAX_VALUE }
    }
}

internal val destinations = listOf(BridgePage.Home, BridgePage.Folders)
internal val toolbarHeight = 64.dp
private val toolbarPadding = PaddingValues(top = 16.dp, bottom = 24.dp)
private val defaultActionClearance = toolbarHeight + toolbarPadding.calculateTopPadding() + toolbarPadding.calculateBottomPadding()
private val LocalActionClearance = compositionLocalOf { defaultActionClearance }
internal val actionClearance @Composable get() = LocalActionClearance.current
internal val pageWidth = 580.dp
internal val rowInset = 18.dp
internal val rowIconSize = 34.dp
internal val deviceIconSize = 40.dp
internal val listLeadingWidth = 36.dp
internal val leadingWidth = deviceIconSize + 10.dp
internal val rowActionSize = 52.dp
internal val showRowIcons @Composable get() = LocalDensity.current.fontScale < 1.4f
internal val pageShape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp)

internal data class PillBounds(val left: Float, val right: Float, val verticalShrink: Float)

internal fun slidingPillBounds(leftEdge: Float, rightEdge: Float, slots: Int, width: Float, height: Float): PillBounds {
    if (slots <= 0 || width <= 0f || height <= 0f) return PillBounds(0f, 0f, 0f)
    val slot = width / slots
    val start = minOf(leftEdge, rightEdge)
    val end = maxOf(leftEdge, rightEdge)
    val span = (end - start).coerceAtLeast(0.85f)
    val center = ((start + end) / 2f).coerceIn(span / 2f, slots - span / 2f)
    val leftPx = ((center - span / 2f) * slot).coerceIn(0f, width)
    val rightPx = ((center + span / 2f) * slot).coerceIn(leftPx, width)
    val stretch = (end - start - 1f).coerceAtLeast(0f)
    val shrink = height * (stretch * 0.075f).coerceAtMost(0.09f)
    return PillBounds(leftPx, rightPx, shrink)
}

@Composable
private fun RowScope.ToolbarTab(
    tab: BridgePage, selected: Boolean, trayCount: Int, dense: Boolean, iconsOnly: Boolean,
    onPressChanged: (Boolean) -> Unit, onClick: () -> Unit
) {
    val colors = MaterialTheme.colorScheme
    val haptics = LocalHapticFeedback.current
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    LaunchedEffect(pressed) { onPressChanged(pressed) }
    val pressScale by animateFloatAsState(
        if (pressed) 0.92f else 1f,
        spring(dampingRatio = 0.55f, stiffness = 560f),
        label = "Navigation press scale"
    )
    val contentColor by animateColorAsState(
        if (selected) colors.tertiary else colors.onSurfaceVariant,
        spring(dampingRatio = 1f, stiffness = 700f),
        label = "Navigation content color"
    )
    val hasFiles = tab == BridgePage.Home && trayCount > 0
    Column(
        Modifier.weight(1f).fillMaxHeight().clip(if (dense) RoundedCornerShape(16.dp) else CircleShape)
            .selectable(selected, interactionSource = interaction, indication = null, role = Role.Tab) {
                if (!selected) haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                onClick()
            }
            .semantics {
                if (hasFiles) stateDescription = qty(R.plurals.tray_count, trayCount)
            }
            .graphicsLayer {
                scaleX = pressScale
                scaleY = pressScale
            },
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center
    ) {
        Box(Modifier.size(32.dp, 26.dp), contentAlignment = Alignment.Center) {
            Icon(painterResource(if (selected) tab.activeIcon else tab.icon), if (iconsOnly) tab.label else null, Modifier.size(23.dp),
                tint = contentColor)
            if (hasFiles && !selected) Box(Modifier.offset(x = 12.dp, y = (-8).dp).size(7.dp)
                .background(colors.tertiary, CircleShape))
        }
        if (!iconsOnly) Text(tab.label, style = MaterialTheme.typography.labelMedium, maxLines = 1,
            fontWeight = if (selected) FontWeight.Bold else FontWeight.Normal,
            color = contentColor)
    }
}

@Composable
internal fun BridgeViewport(content: @Composable BoxScope.(Modifier) -> Unit) {
    val density = LocalDensity.current
    var clearance by remember { mutableStateOf(defaultActionClearance) }
    CompositionLocalProvider(LocalActionClearance provides clearance) {
        Box(Modifier.fillMaxSize().safeDrawingPadding(), contentAlignment = Alignment.TopCenter) {
            content(Modifier.align(Alignment.BottomCenter).onSizeChanged {
                clearance = with(density) { it.height.toDp() }
            })
        }
    }
}

@Composable
internal fun BridgeToolbar(
    page: BridgePage, trayCount: Int, onSend: () -> Unit, onPage: (BridgePage) -> Unit,
    modifier: Modifier = Modifier
) {
    val colors = MaterialTheme.colorScheme
    val dark = LocalAppearance.current.isDark()
    val pillColor = if (dark) colors.surfaceContainerHighest else colors.surface
    val barBorder = colors.outlineVariant.copy(alpha = if (dark) 0.55f else 0.72f)
    val selectedIndex = destinations.indexOf(page).coerceAtLeast(0)
    val leftEdge = remember { Animatable(selectedIndex.toFloat()) }
    val rightEdge = remember { Animatable((selectedIndex + 1).toFloat()) }
    var activePressed by remember { mutableStateOf(false) }
    val activePressScale by animateFloatAsState(
        if (activePressed) 0.96f else 1f,
        spring(dampingRatio = 0.6f, stiffness = 560f),
        label = "Capsule press"
    )
    LaunchedEffect(selectedIndex) {
        activePressed = false
        val targetLeft = selectedIndex.toFloat()
        val targetRight = (selectedIndex + 1).toFloat()
        if (leftEdge.value == targetLeft && rightEdge.value == targetRight) return@LaunchedEffect
        val movingRight = targetLeft > leftEdge.value
        val leading = spring<Float>(dampingRatio = 0.76f, stiffness = 560f)
        val trailing = spring<Float>(dampingRatio = 0.80f, stiffness = 260f)
        launch { leftEdge.animateTo(targetLeft, if (movingRight) trailing else leading) }
        launch { rightEdge.animateTo(targetRight, if (movingRight) leading else trailing) }
    }
    val fabInteraction = remember { MutableInteractionSource() }
    val fabPressed by fabInteraction.collectIsPressedAsState()
    val fabScale by animateFloatAsState(
        if (fabPressed) 0.95f else 1f,
        spring(dampingRatio = 0.6f, stiffness = 560f),
        label = "Send button press"
    )
    val measure = rememberTextMeasurer()
    val density = LocalDensity.current
    val tabStyle = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Bold)
    val sendStyle = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.Bold)
    val tabSizes = destinations.map { measure.measure(it.label, tabStyle, softWrap = false).size }
    val tabWidth = with(density) { tabSizes.maxOf { it.width }.toDp() }
    val tabHeight = with(density) { tabSizes.maxOf { it.height }.toDp() }
    val sendWidth = with(density) { measure.measure(tr(R.string.send), sendStyle, softWrap = false).size.width.toDp() }
    val barHeight = maxOf(toolbarHeight, tabHeight + 44.dp)
    val minTabs = maxOf(48.dp, tabWidth + 12.dp) * destinations.size + 10.dp
    BoxWithConstraints(modifier.fillMaxWidth().padding(toolbarPadding), contentAlignment = Alignment.Center) {
        val available = minOf(maxWidth - 32.dp, 368.dp)
        val gap = if (available < 360.dp) 12.dp else 14.dp
        val dense = available < minTabs + gap + 58.dp
        val spacing = if (dense) 8.dp else gap
        val actionHeight = if (dense) 48.dp else if (available < 330.dp) 54.dp else 58.dp
        val iconPad = (actionHeight - 22.dp) / 2
        val width = if (dense) minOf(maxWidth - 16.dp, 368.dp) else available
        val iconsOnly = width < (tabWidth + 2.dp) * destinations.size + 10.dp
        val stacked = width < minTabs + spacing + actionHeight + 6.dp + sendWidth
        @Composable fun SendAction() {
            Surface(
                onClick = onSend,
                modifier = Modifier
                    .height(actionHeight)
                    .widthIn(min = actionHeight)
                    .graphicsLayer {
                        scaleX = fabScale
                        scaleY = fabScale
                    },
                shape = RoundedCornerShape(18.dp),
                color = colors.tertiaryContainer,
                contentColor = colors.onTertiaryContainer,
                shadowElevation = 1.dp,
                interactionSource = fabInteraction
            ) {
                Row(
                    Modifier.padding(horizontal = iconPad),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.Center
                ) {
                    Icon(painterResource(R.drawable.ic_send), tr(R.string.send), Modifier.size(22.dp))
                    Spacer(Modifier.width(6.dp))
                    Text(tr(R.string.send), style = sendStyle, maxLines = 1)
                }
            }
        }
        Column(Modifier.width(width.coerceAtLeast(0.dp)), horizontalAlignment = Alignment.End,
            verticalArrangement = Arrangement.spacedBy(spacing)) {
            if (stacked) SendAction()
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(spacing)) {
                Surface(
                    Modifier.weight(1f).height(if (iconsOnly) toolbarHeight else barHeight),
                    shape = if (dense) RoundedCornerShape(20.dp) else CircleShape,
                    color = colors.surfaceContainer,
                    shadowElevation = 1.dp,
                    border = BorderStroke(0.75.dp, barBorder)
                ) {
                    Box(Modifier.fillMaxSize().padding(5.dp).drawBehind {
                        val pill = slidingPillBounds(leftEdge.value, rightEdge.value, destinations.size,
                            size.width, size.height)
                        val rawW = pill.right - pill.left
                        val rawH = (size.height - pill.verticalShrink).coerceAtLeast(0f)
                        val w = rawW * activePressScale
                        val h = rawH * activePressScale
                        val left = pill.left + (rawW - w) / 2f
                        val top = (size.height - h) / 2f
                        val radius = if (dense) CornerRadius(16.dp.toPx()) else CornerRadius(h / 2f, h / 2f)
                        drawRoundRect(
                            color = pillColor,
                            topLeft = Offset(left, top),
                            size = Size(w, h),
                            cornerRadius = radius
                        )
                    }) {
                        Row(Modifier.fillMaxSize().selectableGroup()) {
                            destinations.forEachIndexed { index, tab ->
                                val isSelected = index == selectedIndex
                                ToolbarTab(
                                    tab = tab,
                                    selected = isSelected,
                                    trayCount = trayCount,
                                    dense = dense,
                                    iconsOnly = iconsOnly,
                                    onPressChanged = { pressed ->
                                        if (isSelected) activePressed = pressed
                                        else if (!pressed) activePressed = false
                                    }
                                ) { onPage(tab) }
                            }
                        }
                    }
                }
                if (!stacked) SendAction()
            }
        }
    }
}

@Composable
internal fun BridgeHeader(title: String?, onBack: (() -> Unit)? = null, home: Boolean = false,
                          actions: @Composable RowScope.() -> Unit = {}) {
    HeaderRow(Modifier.fillMaxWidth().heightIn(min = 62.dp).padding(horizontal = rowInset), leading = {
        Row(verticalAlignment = Alignment.CenterVertically) {
            if (onBack != null) IconButton(onClick = onBack) {
                Icon(painterResource(R.drawable.chevron), tr(R.string.back), Modifier.rotate(90f).size(24.dp))
            }
            if (home && title == null) {
                Icon(painterResource(R.drawable.ic_bridge), null, tint = MaterialTheme.colorScheme.tertiary)
                Spacer(Modifier.width(8.dp))
            }
            val label = buildAnnotatedString {
                if (title == null) {
                    withStyle(SpanStyle(fontWeight = FontWeight.ExtraBold)) { append("Flit") }
                    withStyle(SpanStyle(color = MaterialTheme.colorScheme.onSurfaceVariant,
                        fontWeight = FontWeight.Normal)) { append("Kin") }
                } else append(title)
            }
            Text(label, Modifier.weight(1f, fill = false).semantics { heading() }, maxLines = 2, overflow = TextOverflow.Ellipsis,
                style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold,
                fontSize = when {
                    LocalDensity.current.fontScale > 1.4f -> 18.sp
                    home -> 29.sp
                    else -> 22.sp
                }, letterSpacing = if (home) (-1).sp else (-0.5).sp)
        }
    }) {
        Row(verticalAlignment = Alignment.CenterVertically, content = actions)
    }
}

@Composable
internal fun BridgeSearchHeader(
    input: TextFieldValue, onValueChange: (TextFieldValue) -> Unit, placeholder: String,
    field: FocusRequester, onExit: () -> Unit, onClear: () -> Unit = { onValueChange(TextFieldValue()) },
    actions: @Composable RowScope.() -> Unit = {}
) {
    val colors = MaterialTheme.colorScheme
    val focus = LocalFocusManager.current
    Row(Modifier.fillMaxWidth().heightIn(min = 62.dp).padding(horizontal = rowInset),
        verticalAlignment = Alignment.CenterVertically) {
        IconButton(onClick = onExit) {
            Icon(painterResource(R.drawable.chevron), tr(R.string.exit_search), Modifier.rotate(90f))
        }
        OutlinedTextField(input, onValueChange, Modifier.weight(1f).focusRequester(field),
            shape = RoundedCornerShape(20.dp),
            colors = OutlinedTextFieldDefaults.colors(
                focusedContainerColor = colors.surfaceContainer, unfocusedContainerColor = colors.surfaceContainer,
                focusedBorderColor = colors.tertiary.copy(alpha = 0.6f), unfocusedBorderColor = Color.Transparent,
                cursorColor = colors.tertiary
            ),
            placeholder = { Text(placeholder, maxLines = 1, overflow = TextOverflow.Ellipsis) },
            singleLine = true, keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
            keyboardActions = KeyboardActions(onSearch = { focus.clearFocus() }),
            trailingIcon = if (input.text.isEmpty()) null else {{
                IconButton(onClick = onClear) {
                    Icon(painterResource(R.drawable.ic_close), tr(R.string.clear_search))
                }
            }})
        actions()
    }
}

@Composable
internal fun HeaderRow(modifier: Modifier, leading: @Composable () -> Unit, trailing: @Composable () -> Unit) {
    Layout(modifier = modifier, content = {
        Box { leading() }
        Box { trailing() }
    }) { items, constraints ->
        val loose = constraints.copy(minWidth = 0, minHeight = 0)
        val heading = items[0].measure(loose)
        val trailing = items[1].measure(loose)
        val stack = heading.width + trailing.width > constraints.maxWidth
        val needed = if (stack) heading.height + trailing.height else maxOf(heading.height, trailing.height)
        val height = needed.coerceIn(constraints.minHeight, constraints.maxHeight)
        layout(constraints.maxWidth, height) {
            heading.placeRelative(0, if (stack) 0 else (height - heading.height) / 2)
            trailing.placeRelative(constraints.maxWidth - trailing.width,
                if (stack) heading.height else (height - trailing.height) / 2)
        }
    }
}

@Composable
internal fun TaskSheetHeader(title: String, dismiss: () -> Unit, stopLabel: String? = null,
                             onBack: (() -> Unit)? = null) {
    @Composable fun RowScope.headingText() {
        if (onBack != null) IconButton(onClick = onBack) {
            Icon(painterResource(R.drawable.chevron), tr(R.string.back), Modifier.rotate(90f).size(22.dp))
        }
        Text(title, Modifier.weight(1f, fill = stopLabel == null).semantics { heading() },
            style = MaterialTheme.typography.titleLarge.copy(lineBreak = LineBreak.Heading,
                fontSize = if (showRowIcons) 22.sp else 18.sp))
    }
    if (stopLabel == null) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            headingText()
            IconButton(onClick = dismiss) {
                Icon(painterResource(R.drawable.ic_close), tr(R.string.close))
            }
        }
    } else {
        HeaderRow(Modifier.fillMaxWidth(), leading = {
            Row(verticalAlignment = Alignment.CenterVertically) { headingText() }
        }) {
            val colors = MaterialTheme.colorScheme
            FilledTonalButton(
                onClick = dismiss,
                modifier = Modifier.heightIn(min = if (showRowIcons) 40.dp else 48.dp),
                shape = CircleShape,
                colors = ButtonDefaults.filledTonalButtonColors(
                    containerColor = colors.surfaceContainer,
                    contentColor = colors.onSurface
                ),
                contentPadding = PaddingValues(horizontal = 14.dp, vertical = 6.dp)
            ) {
                Text(stopLabel, style = MaterialTheme.typography.labelLarge, fontWeight = FontWeight.Medium)
            }
        }
    }
}

internal val sheetInsets: @Composable () -> WindowInsets = { WindowInsets.safeDrawing }

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun BridgeSheet(
    onDismiss: () -> Unit,
    canDismiss: () -> Boolean = { true },
    gesturesEnabled: Boolean = true,
    secure: Boolean = false,
    containerColor: Color = MaterialTheme.colorScheme.surface,
    content: @Composable ColumnScope.() -> Unit
) {
    val allow by rememberUpdatedState(canDismiss)
    val dismiss by rememberUpdatedState(onDismiss)
    val reduced = rememberReducedSheetMotion()
    val motion = MaterialTheme.motionScheme
    val state = rememberBottomSheetState(SheetValue.Hidden, setOf(SheetValue.Hidden, SheetValue.Expanded),
        confirmValueChange = { it != SheetValue.Hidden || allow() })
    MaterialTheme(motionScheme = if (reduced) ReducedSheetMotion else motion) {
        ModalBottomSheet(
            onDismissRequest = { if (allow()) dismiss() },
            sheetState = state,
            sheetGesturesEnabled = gesturesEnabled,
            containerColor = containerColor,
            contentWindowInsets = sheetInsets,
            properties = ModalBottomSheetProperties(
                securePolicy = if (secure) SecureFlagPolicy.SecureOn else SecureFlagPolicy.Inherit,
                shouldDismissOnBackPress = !reduced && allow()
            )
        ) {
            val scope = rememberCoroutineScope()
            // Wait for a committed back gesture instead of scaling the sheet during the swipe.
            BackHandler(enabled = reduced) {
                if (allow()) scope.launch {
                    state.hide()
                    if (!state.isVisible && allow()) dismiss()
                }
            }
            MaterialTheme(motionScheme = motion) { content() }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun TaskListSheet(title: String, dismiss: () -> Unit, stopLabel: String? = null,
                           onBack: (() -> Unit)? = null, content: LazyListScope.() -> Unit) {
    BridgeSheet(onDismiss = dismiss) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 22.dp)) {
            TaskSheetHeader(title, dismiss, stopLabel, onBack)
            LazyColumn(Modifier.fillMaxWidth(), contentPadding = PaddingValues(top = 8.dp, bottom = 24.dp),
                content = content)
        }
    }
}

@Composable
internal fun BridgeConfirmDialog(
    onDismiss: () -> Unit,
    title: String,
    confirmLabel: String,
    onConfirm: () -> Unit,
    dismissLabel: String = tr(R.string.cancel),
    onDismissAction: () -> Unit = onDismiss,
    destructive: Boolean = false,
    confirmEnabled: Boolean = true,
    dismissEnabled: Boolean = true,
    properties: DialogProperties = DialogProperties(),
    text: @Composable () -> Unit
) {
    val colors = MaterialTheme.colorScheme
    AlertDialog(
        onDismissRequest = onDismiss,
        properties = properties,
        containerColor = colors.surface,
        shape = RoundedCornerShape(24.dp),
        title = { Text(title) },
        text = { Column(Modifier.verticalScroll(rememberScrollState())) { text() } },
        confirmButton = {
            TextButton(onClick = onConfirm, enabled = confirmEnabled) {
                Text(confirmLabel, color = if (destructive) colors.error else Color.Unspecified)
            }
        },
        dismissButton = {
            TextButton(onClick = onDismissAction, enabled = dismissEnabled) { Text(dismissLabel) }
        }
    )
}

@Composable
internal fun BridgeDropdownMenu(
    expanded: Boolean,
    onDismissRequest: () -> Unit,
    content: @Composable ColumnScope.() -> Unit
) {
    DropdownMenu(
        expanded = expanded,
        onDismissRequest = onDismissRequest,
        shape = RoundedCornerShape(16.dp),
        containerColor = MaterialTheme.colorScheme.surface,
        content = content
    )
}

internal fun cardGroupShape(index: Int, count: Int, outer: Dp = 20.dp): RoundedCornerShape {
    val top = if (index == 0) outer else 0.dp
    val bottom = if (index == count - 1) outer else 0.dp
    return RoundedCornerShape(topStart = top, topEnd = top, bottomStart = bottom, bottomEnd = bottom)
}

@Composable
internal fun PageBody(content: @Composable ColumnScope.() -> Unit) {
    Surface(Modifier.fillMaxSize(), shape = pageShape) {
        Column(content = content)
    }
}

@Composable
internal fun LeadingIcon(@DrawableRes icon: Int, tint: Color = MaterialTheme.colorScheme.onSurfaceVariant, size: Dp = 20.dp) {
    Box(Modifier.width(listLeadingWidth)) {
        Icon(painterResource(icon), null, Modifier.size(size), tint = tint)
    }
}

@Composable
internal fun RowBadge(@DrawableRes icon: Int, tint: Color, size: Dp = rowIconSize, container: Color? = null) {
    val iconSize = when {
        size >= 52.dp -> 32.dp
        size >= deviceIconSize -> 24.dp
        size <= 30.dp -> 17.dp
        else -> 20.dp
    }
    Box(Modifier.size(size).background(container ?: tint.copy(alpha = 0.11f), RoundedCornerShape(if (size <= 30.dp) 9.dp else 10.dp)),
        contentAlignment = Alignment.Center) {
        Icon(painterResource(icon), null, Modifier.size(iconSize), tint = tint)
    }
}

@Composable
internal fun RowAction(
    @DrawableRes icon: Int, label: String, enabled: Boolean = true,
    containerColor: Color = MaterialTheme.colorScheme.surfaceContainer,
    contentColor: Color = MaterialTheme.colorScheme.primary, onClick: () -> Unit
) {
    IconButton(onClick = onClick, enabled = enabled, modifier = Modifier.size(48.dp),
        colors = IconButtonDefaults.iconButtonColors(contentColor = contentColor)) {
        Box(Modifier.size(38.dp).background(containerColor, CircleShape), contentAlignment = Alignment.Center) {
            Icon(painterResource(icon), label, Modifier.size(20.dp))
        }
    }
}

@Composable
internal fun LeadingBadge(@DrawableRes icon: Int, tint: Color, size: Dp = rowIconSize, container: Color? = null) {
    Box(Modifier.width(if (size <= 30.dp) size + 10.dp else leadingWidth)) { RowBadge(icon, tint, size, container) }
}

@Composable
internal fun DeviceBadge(device: PeerStatus, cutout: Color, size: Dp = deviceIconSize, muted: Boolean = false) {
    val colors = MaterialTheme.colorScheme
    val dark = LocalAppearance.current.isDark()
    val online = device.online || device.readyToReceive
    val palette = device.peer.folderPalette
    Box(Modifier.width(maxOf(leadingWidth, size))) {
        Box {
            if (muted) RowBadge(device.peer.icon, colors.outline, size, colors.surfaceContainer)
            else RowBadge(device.peer.icon, palette.icon(dark), size, container = palette.container(dark))
            if (online || muted) Box(Modifier.align(Alignment.BottomEnd).offset(x = 2.dp, y = 2.dp)
                .size(if (size > deviceIconSize) 14.dp else 11.dp)
                .background(if (muted) colors.outline else colors.tertiary, CircleShape).border(2.dp, cutout, CircleShape))
        }
    }
}

@Composable
internal fun DeviceTitle(device: PeerStatus, name: String = device.peer.name, compact: Boolean = false,
                         fontWeight: FontWeight? = null) {
    val singleLine = compact && name.all { it in '!'..'~' }
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text(name, Modifier.weight(1f, fill = false), style = MaterialTheme.typography.titleMedium,
            fontWeight = fontWeight,
            maxLines = if (singleLine) 1 else 2,
            overflow = if (singleLine) TextOverflow.MiddleEllipsis else TextOverflow.Ellipsis)
        device.nameTag?.let {
            Text(it, Modifier.padding(start = 6.dp), style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

@Composable
internal fun AdaptiveLabel(line: String, stacked: String, style: TextStyle, modifier: Modifier = Modifier) {
    val measure = rememberTextMeasurer()
    BoxWithConstraints(modifier.fillMaxWidth()) {
        val narrow = line != stacked && measure.measure(line, style).size.width > constraints.maxWidth
        Text(if (narrow) stacked else line, Modifier.fillMaxWidth(), style = style)
    }
}

@Composable
internal fun <T> RadioOptions(options: List<T>, current: T, label: (T) -> String, onSelect: (T) -> Unit) {
    Column(Modifier.selectableGroup()) {
        options.forEach { option ->
            val selected = current == option
            Row(Modifier.fillMaxWidth().heightIn(min = 48.dp)
                .selectable(selected, role = Role.RadioButton) { onSelect(option) },
                verticalAlignment = Alignment.CenterVertically) {
                RadioButton(selected, onClick = null, modifier = Modifier.padding(horizontal = 12.dp))
                Text(label(option), Modifier.fillMaxWidth(), style = MaterialTheme.typography.labelLarge)
            }
        }
    }
}

@Composable
internal fun <T> BridgeTabs(
    options: List<T>, current: T, label: (T) -> String, modifier: Modifier = Modifier, onSelect: (T) -> Unit
) {
    val colors = MaterialTheme.colorScheme
    val measure = rememberTextMeasurer()
    val style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.Bold)
    val labels = options.map(label)
    val widths = with(LocalDensity.current) {
        labels.map { text ->
            maxOf(48.dp.toPx(), measure.measure(text, style, softWrap = false).size.width + 6.dp.toPx())
        }
    }
    Surface(modifier.fillMaxWidth(), shape = RoundedCornerShape(24.dp), color = colors.surfaceContainer) {
        BoxWithConstraints(Modifier.fillMaxWidth().padding(3.dp)) {
            val equal = widths.all { it * options.size <= constraints.maxWidth }
            val extra = (constraints.maxWidth - widths.sum()) / options.size
            if (extra < 0f) {
                RadioOptions(options, current, label, onSelect)
                return@BoxWithConstraints
            }
            Row(Modifier.fillMaxWidth().selectableGroup()) {
                options.forEachIndexed { index, option ->
                    val selected = current == option
                    val weight = if (equal) 1f else widths[index] + extra
                    Surface(modifier = Modifier.weight(weight), shape = RoundedCornerShape(21.dp),
                        color = if (selected) colors.primaryContainer else colors.surfaceContainer) {
                        Box(Modifier.selectable(selected, role = Role.Tab) { onSelect(option) }
                            .heightIn(min = 48.dp).padding(vertical = 6.dp), contentAlignment = Alignment.Center) {
                            Text(labels[index], Modifier.fillMaxWidth(), textAlign = TextAlign.Center,
                                style = MaterialTheme.typography.labelLarge,
                                fontWeight = if (selected) FontWeight.Bold else FontWeight.Normal,
                                color = if (selected) colors.onPrimaryContainer else colors.onSurfaceVariant)
                        }
                    }
                }
            }
        }
    }
}

@Composable
internal fun Heading(title: String, top: Dp = 16.dp) {
    val colors = MaterialTheme.colorScheme
    Row(Modifier.fillMaxWidth().padding(horizontal = rowInset).padding(top = top, bottom = 4.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(title, Modifier.semantics { heading() }, style = MaterialTheme.typography.labelLarge,
            fontWeight = FontWeight.SemiBold, color = colors.onSurfaceVariant)
        HorizontalDivider(Modifier.weight(1f), thickness = Dp.Hairline, color = colors.outlineVariant)
    }
}

@Composable
internal fun Arrow(degrees: Float = -90f) {
    Box(Modifier.width(rowActionSize), contentAlignment = Alignment.Center) {
        Icon(painterResource(R.drawable.chevron), null, Modifier.rotate(degrees), tint = MaterialTheme.colorScheme.secondary)
    }
}

@Composable
internal fun BridgeProgressBar(progress: (() -> Float)? = null, modifier: Modifier = Modifier, height: Dp = 5.dp) {
    val colors = MaterialTheme.colorScheme
    val bar = modifier.fillMaxWidth().height(height).clip(CircleShape)
    if (progress == null) {
        LinearProgressIndicator(
            modifier = bar,
            color = colors.tertiary,
            trackColor = colors.surfaceContainerHighest,
            strokeCap = StrokeCap.Round
        )
    } else {
        LinearProgressIndicator(
            progress = progress,
            modifier = bar,
            color = colors.tertiary,
            trackColor = colors.surfaceContainerHighest,
            strokeCap = StrokeCap.Round,
            drawStopIndicator = {}
        )
    }
}

@Composable
internal fun BridgeSheetNotice(text: String, modifier: Modifier = Modifier, error: Boolean = false) {
    val colors = MaterialTheme.colorScheme
    val tint = if (error) colors.error else colors.onSurfaceVariant
    Surface(
        modifier.fillMaxWidth(),
        shape = RoundedCornerShape(14.dp),
        color = if (error) colors.error.copy(alpha = 0.08f) else colors.surfaceContainer
    ) {
        Text(
            text,
            Modifier.padding(horizontal = 14.dp, vertical = 10.dp),
            style = MaterialTheme.typography.bodySmall,
            color = tint
        )
    }
}

internal val bridgeSwitchHeight = 28.dp
internal val switchMotion = tween<Float>(230)

// The parent row owns the touch target and switch semantics.
@Composable
internal fun BridgeSwitch(checked: Boolean, modifier: Modifier = Modifier, enabled: Boolean = true) {
    val colors = MaterialTheme.colorScheme
    val progress by animateFloatAsState(if (checked) 1f else 0f, switchMotion, label = "Switch")
    val active = lerp(colors.tertiary, colors.tertiaryContainer, 0.1f)
    val inactiveThumb = lerp(colors.outline, colors.surface, 0.13f)
    Box(modifier.size(46.dp, bridgeSwitchHeight).alpha(if (enabled) 1f else 0.45f)
        .background(lerp(colors.outlineVariant, active, progress), CircleShape),
        contentAlignment = BiasAlignment(2f * progress - 1f, 0f)) {
        Box(Modifier.size(bridgeSwitchHeight).drawBehind {
            drawCircle(lerp(inactiveThumb, colors.onTertiary, progress), (8 + 2 * progress).dp.toPx())
        }, contentAlignment = Alignment.Center) {
            Icon(painterResource(R.drawable.ic_check), null, Modifier.size(14.dp),
                tint = active.copy(alpha = (2 * progress - 1f).coerceAtLeast(0f)))
        }
    }
}

@Composable
internal fun SheetActionRow(
    @DrawableRes icon: Int,
    tint: Color,
    title: String,
    summary: String? = null,
    enabled: Boolean = true,
    arrowDegrees: Float = -90f,
    onClick: () -> Unit
) {
    val colors = MaterialTheme.colorScheme
    val alpha = if (enabled) 1f else 0.45f
    Row(
        Modifier.fillMaxWidth()
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .heightIn(min = 56.dp)
            .padding(start = 14.dp, end = 4.dp, top = 10.dp, bottom = 10.dp),
        verticalAlignment = Alignment.CenterVertically
    ) {
        if (showRowIcons) {
            LeadingIcon(icon, tint.copy(alpha = tint.alpha * alpha))
        }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(
                title,
                style = MaterialTheme.typography.bodyLarge,
                fontWeight = FontWeight.Medium,
                color = if (enabled) colors.onSurface else colors.onSurfaceVariant
            )
            if (summary != null) {
                Text(
                    summary,
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.onSurfaceVariant
                )
            }
        }
        Box(Modifier.width(rowActionSize), contentAlignment = Alignment.Center) {
            Icon(
                painterResource(R.drawable.chevron),
                null,
                Modifier.size(18.dp).rotate(arrowDegrees),
                tint = colors.secondary.copy(alpha = alpha)
            )
        }
    }
}

@Composable
internal fun InfoRow(
    modifier: Modifier, leading: @Composable () -> Unit,
    title: @Composable () -> Unit, summary: @Composable () -> Unit,
    verticalSpacing: Dp = 3.dp, fullWidthSummary: Boolean = false, contentModifier: Modifier = Modifier,
    trailing: @Composable () -> Unit
) {
    if (!showRowIcons || fullWidthSummary) {
        Column(modifier.then(contentModifier), verticalArrangement = Arrangement.spacedBy(verticalSpacing)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                if (showRowIcons) leading()
                Box(Modifier.weight(1f).padding(end = 10.dp)) { title() }
                trailing()
            }
            summary()
        }
    } else {
        Row(modifier, verticalAlignment = Alignment.CenterVertically) {
            leading()
            Column(Modifier.weight(1f).padding(end = 10.dp).then(contentModifier),
                verticalArrangement = Arrangement.spacedBy(verticalSpacing)) {
                title()
                summary()
            }
            trailing()
        }
    }
}
