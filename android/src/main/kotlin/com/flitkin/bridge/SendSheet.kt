package com.flitkin.bridge

import android.widget.Toast
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import java.util.UUID
import kotlinx.coroutines.delay

@Composable
internal fun SendActionFooter(
    showDivider: Boolean,
    modifier: Modifier = Modifier,
    horizontalPadding: Dp = 22.dp,
    bottomPadding: Dp = 18.dp,
    content: @Composable ColumnScope.() -> Unit
) {
    Column(modifier.fillMaxWidth()) {
        if (showDivider) HorizontalDivider(color = MaterialTheme.colorScheme.outlineVariant)
        Column(Modifier.fillMaxWidth().padding(horizontal = horizontalPadding)
            .padding(top = 10.dp, bottom = bottomPadding),
            verticalArrangement = Arrangement.spacedBy(8.dp), content = content)
    }
}

@Composable
internal fun SendPanel(onDismiss: () -> Unit, canDismiss: () -> Boolean = { true },
                       footer: (@Composable ColumnScope.() -> Unit)? = null,
                       content: @Composable ColumnScope.() -> Unit) {
    BridgeSheet(onDismiss, canDismiss) {
        val scroll = rememberScrollState()
        if (footer == null) {
            PanelBody(scroll = scroll, content = content)
        } else {
            Column(Modifier.fillMaxWidth()) {
                PanelBody(Modifier.weight(1f, fill = false), scroll = scroll, bottom = 12.dp, content = content)
                SendActionFooter(showDivider = scroll.canScrollForward, content = footer)
            }
        }
    }
}

@Composable
private fun PanelBody(modifier: Modifier = Modifier, scroll: ScrollState = rememberScrollState(),
                      bottom: Dp = 24.dp, content: @Composable ColumnScope.() -> Unit) {
    Column(modifier.fillMaxWidth().verticalScroll(scroll).padding(horizontal = 22.dp)
        .padding(bottom = bottom), verticalArrangement = Arrangement.spacedBy(12.dp), content = content)
}

@Composable
internal fun SendSheet(
    draft: SendDraft, enable: () -> Unit, home: () -> Unit, onDismiss: () -> Unit,
    trayCount: Int = 0, onTray: () -> Unit = {}, onStaged: (Int) -> Unit = {}
) {
    val context = LocalContext.current
    val state by Bridge.state.collectAsStateWithLifecycle()
    LifecycleResumeEffect(state.enabled) {
        val work = Bridge.beginWork()
        onPauseOrDispose { work?.close() }
    }
    var oneShot by remember(draft) { mutableStateOf<ShotEntry?>(null) }
    var discard by remember(draft) { mutableStateOf<Pair<DraftLoss, () -> Unit>?>(null) }
    fun leave(consumingFiles: Boolean = false, action: () -> Unit) {
        val loss = draft.lossOnExit(consumingFiles)
        if (loss == null) action() else discard = loss to action
    }
    fun close() {
        when {
            draft.staging != null -> return
            draft.pending != null -> if (!draft.resumeFiles()) onDismiss()
            else -> leave(action = onDismiss)
        }
    }
    fun openOneShot() { oneShot = ShotEntry(draft = draft) }
    val manage = { leave(action = home) }
    fun stage() {
        if (draft.staging != null || draft.documents.isEmpty()) return
        val request = TrayImport(UUID.randomUUID().toString(), draft.documents, fromDraft = true)
        draft.stageError = TrayImports.start(context, request)
        if (draft.stageError == null) draft.staging = request
    }
    SendWindow(::close) {
        val staging = draft.staging
        if (staging != null) {
            PanelBody { ImportStatus(staging) }
            val result by staging.result.collectAsStateWithLifecycle()
            LaunchedEffect(staging, result) {
                val message = result ?: return@LaunchedEffect
                draft.staging = null
                if (message == ImportResult.SUCCESS) {
                    onDismiss()
                    onStaged(staging.files.size)
                } else draft.stageError = message
            }
            return@SendWindow
        }
        val documents = draft.documents
        val items = rememberPickedMetadata(documents)
        val pending = draft.pending
        if (pending != null) {
            val task by Outbox.state.collectAsStateWithLifecycle()
            val transfer = task?.takeIf { it.queueId == pending }
            var progress by remember(pending) { mutableStateOf(false) }
            val focus = LocalFocusManager.current
            LaunchedEffect(pending) {
                focus.clearFocus()
                delay(200)
                progress = true
            }
            val reviewing = transfer?.let { it.multi && it.failed } == true
            if (transfer == null || transfer.outcome != null && !reviewing) LaunchedEffect(pending, transfer) {
                if (transfer?.failed == true) {
                    draft.pending = null
                    draft.error = transfer.outcome
                } else if (draft.resumeFiles()) {
                    transfer?.result?.let { Toast.makeText(context, it, Toast.LENGTH_SHORT).show() }
                } else home()
            }
            if (transfer != null && (progress || reviewing)) {
                SendHeader(::close, null)
                Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState())) {
                    SendingPanel(transfer, ::close)
                }
                return@SendWindow
            }
        }
        val kind = draft.kind
        val files = kind == SendKind.File
        val clipboard = !files && draft.clipboard
        val selection = if (clipboard) draft.clipboardTarget else draft.recipients
        val target = rememberSendTargetState(
            bytes = if (files) items.orEmpty().sumOf { it.size }
                else remember(draft.input.text) { draft.input.text.encodeToByteArray().size.toLong() },
            actionEnabled = draft.folderSend == null && (if (files) !items.isNullOrEmpty() else draft.canSend),
            clipboard = clipboard, selection = selection, pending = pending
        )
        draft.folderSend?.let { request ->
            FolderSendDialog(request) { confirmed ->
                draft.folderSend = null
                if (confirmed > 0) {
                    if (request.files.first() is SendSource.Document) {
                        if (draft.documents.isEmpty()) {
                            if (draft.hasUnsentText) draft.switchTo(SendKind.Text) else home()
                        }
                    } else {
                        if (!draft.resumeFiles()) home()
                    }
                }
            }
        }
        SendEditor(draft, items, ::close, if (files) ::openOneShot else null, target.hasAction, footer = {
            SendTargetAction(target, enable) { targets ->
                if (draft.pending != null || draft.folderSend != null) return@SendTargetAction
                if (files) {
                    val reviewed = items ?: return@SendTargetAction
                    if (reviewed.isEmpty() || draft.documents != documents) return@SendTargetAction
                    leave(consumingFiles = true) {
                        val batch = SendBatch(targets.first(), documents, reviewed = reviewed)
                        if (context.startDirect(batch, targets)) home()
                    }
                } else {
                    val batch = draft.batch(targets.first()) ?: return@SendTargetAction
                    when {
                        !Outbox.start(batch, targets) -> draft.error = msg(R.string.send_start_failed)
                        targets.size > 1 && documents.isEmpty() -> home()
                        else -> draft.pending = batch.id
                    }
                }
            }
        }) { height ->
            if (!files) TextEditor(draft, height)
            else if (documents.isEmpty()) Text(tr(R.string.multi_add_hint),
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (files && documents.isEmpty() && !draft.hasUnsentText) {
                selection.value.singleOrNull()?.let { PendingFiles(it, onStarted = home) }
            }
            SendTargetList(target, selection, chooseOne = clipboard && draft.recipients.value.size > 1, upload = { peer ->
                if (draft.folderSend != null) return@SendTargetList
                if (pending == null && files && !items.isNullOrEmpty() && draft.documents == documents) {
                    draft.folderSend = FolderSend(peer, documents, items) { count ->
                        val saved = documents.take(count).toSet()
                        draft.documents = draft.documents.filterNot { it in saved }
                    }
                } else if (pending == null && !files && !clipboard && draft.canSend) {
                    val body = draft.input.text
                    val text = SendSource.Text(body)
                    draft.folderSend = FolderSend(peer, listOf(text), listOf(text.metadata)) {
                        if (draft.input.text == body) draft.edit(TextFieldValue())
                    }
                }
            }, manage = manage)
            if (files) {
                if (trayCount > 0 && draft.documents.isEmpty()) {
                    OutlinedButton(onClick = { leave(action = onTray) }, modifier = Modifier.fillMaxWidth()) {
                        Icon(painterResource(R.drawable.ic_tray), null, Modifier.size(20.dp))
                        Spacer(Modifier.width(8.dp))
                        Text(tr(R.string.send_from_tray, trayCount))
                    }
                }
                if (!items.isNullOrEmpty()) {
                    AddToTrayButton { leave(consumingFiles = true, action = ::stage) }
                    draft.stageError?.error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
                    Text(tr(R.string.tray_copy_policy), style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
        }
        oneShot?.let { OneShotSheet(state, it, enable) { oneShot = null } }
        discard?.let { (loss, action) ->
            DiscardDraftDialog(loss, dismiss = { discard = null }, keep = {
                discard = null
                when (loss) {
                    DraftLoss.Text -> draft.switchTo(SendKind.Text)
                    DraftLoss.Files -> draft.switchTo(SendKind.File)
                    DraftLoss.Both -> Unit
                }
            }) {
                discard = null
                action()
            }
        }
    }
}

@Composable
internal fun SendWindow(close: () -> Unit, content: @Composable ColumnScope.() -> Unit) {
    Dialog(onDismissRequest = close, properties = DialogProperties(
        dismissOnClickOutside = false, usePlatformDefaultWidth = false, decorFitsSystemWindows = false
    )) {
        FullScreenBars()
        Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.surface) {
            Box(Modifier.fillMaxSize().safeDrawingPadding(), contentAlignment = Alignment.TopCenter) {
                Column(Modifier.widthIn(max = pageWidth).fillMaxSize(), content = content)
            }
        }
    }
}

@Composable
private fun DiscardDraftDialog(loss: DraftLoss, dismiss: () -> Unit, keep: () -> Unit, confirm: () -> Unit) {
    val (title, detail, label) = when (loss) {
        DraftLoss.Text -> Triple(R.string.discard_text_title, R.string.discard_text_detail, R.string.discard_text)
        DraftLoss.Files -> Triple(R.string.discard_files_title, R.string.discard_files_detail, R.string.clear_selection)
        DraftLoss.Both -> Triple(R.string.discard_both_title, R.string.discard_both_detail, R.string.discard_draft)
    }
    BridgeConfirmDialog(
        onDismiss = dismiss, title = tr(title), confirmLabel = tr(label), onConfirm = confirm,
        dismissLabel = tr(R.string.keep_editing), onDismissAction = keep, destructive = true
    ) { Text(tr(detail)) }
}

private val deliveryOptionWidth: Dp
    @Composable get() = 50.dp + 76.dp * LocalDensity.current.fontScale

@Composable
private fun SendHeader(close: () -> Unit, oneShot: (() -> Unit)?) {
    Row(Modifier.fillMaxWidth().heightIn(min = 56.dp).padding(horizontal = 8.dp),
        verticalAlignment = Alignment.CenterVertically) {
        IconButton(onClick = close) {
            Icon(painterResource(R.drawable.ic_close), tr(R.string.close))
        }
        Text(tr(R.string.new_transfer), Modifier.weight(1f).semantics { heading() }, style = MaterialTheme.typography.titleMedium)
        if (oneShot != null) Box {
            var menu by remember { mutableStateOf(false) }
            IconButton(onClick = { menu = true }) {
                Icon(painterResource(R.drawable.ic_more), tr(R.string.transfer_options))
            }
            BridgeDropdownMenu(menu, { menu = false }) {
                DropdownMenuItem(text = { Text(tr(R.string.shot_title)) },
                    leadingIcon = { Icon(painterResource(R.drawable.ic_qr), null) },
                    onClick = { menu = false; oneShot() })
            }
        }
    }
}

@Composable
@OptIn(ExperimentalLayoutApi::class)
private fun SendEditor(
    draft: SendDraft, items: List<FileMetadata>?, close: () -> Unit, oneShot: (() -> Unit)?, showFooter: Boolean,
    footer: @Composable ColumnScope.() -> Unit,
    content: @Composable ColumnScope.(Dp) -> Unit
) {
    val focus = LocalFocusManager.current
    val keyboard = LocalSoftwareKeyboardController.current
    val submitting = if (draft.pending == null) Modifier else Modifier.clearAndSetSemantics {}.pointerInput(Unit) {
        awaitPointerEventScope {
            while (true) awaitPointerEvent(PointerEventPass.Initial)
                .changes.forEach { it.consume() }
        }
    }
    BoxWithConstraints(Modifier.fillMaxSize().then(submitting)) {
        val height = maxHeight
        val kind = draft.kind
        val text = kind == SendKind.Text
        val gap = if (text) ((height - 400.dp) / 16).coerceIn(4.dp, 12.dp) else 12.dp
        val pinFooter = height >= 320.dp && showFooter
        val scroll = key(kind) { rememberScrollState() }
        val fullHeight = if (maxWidth < deliveryOptionWidth * 2 + 52.dp) 550.dp else 448.dp
        val density = LocalDensity.current
        val ime = WindowInsets.ime.getBottom(density)
        val target = WindowInsets.imeAnimationTarget.getBottom(density)
        val available = if (!text || maxOf(ime, target) == 0) Dp.Infinity
            else height - with(density) { (target - WindowInsets.safeDrawing.getBottom(density)).coerceAtLeast(0).toDp() }
        val header: @Composable () -> Unit = {
            AnimatedVisibility(available >= fullHeight) {
                SendHeader(close, oneShot)
            }
            AnimatedVisibility(available >= fullHeight - 56.dp) {
                BridgeTabs(SendKind.entries, kind, { it.label }, Modifier.padding(horizontal = 22.dp)) { next ->
                    if (kind != next) {
                        focus.clearFocus()
                        keyboard?.hide()
                        draft.switchTo(next)
                    }
                }
            }
        }
        Column(Modifier.fillMaxSize()) {
            val scrollHeader = !text && height < 320.dp
            if (!scrollHeader) header()
            key(kind) {
                val viewport = Modifier.fillMaxWidth().padding(top = if (text) 12.dp else 16.dp)
                val body: @Composable () -> Unit = {
                    Column(Modifier.fillMaxWidth().padding(horizontal = 22.dp).padding(bottom = if (pinFooter) 12.dp else 24.dp),
                        verticalArrangement = Arrangement.spacedBy(gap)) {
                        content(height)
                        if (!pinFooter && showFooter) footer()
                    }
                }
                val canScrollForward = if (kind == SendKind.File) {
                    val list = rememberLazyListState()
                    FileEditor(draft, items, list, viewport.weight(1f), if (scrollHeader) header else null, body)
                    list.canScrollForward
                } else {
                    Box(viewport.weight(1f).verticalScroll(scroll)) { body() }
                    scroll.canScrollForward
                }
                if (pinFooter) {
                    val bottom = if (text) ((height - 420.dp) / 6).coerceIn(6.dp, 18.dp) else 18.dp
                    SendActionFooter(showDivider = canScrollForward, bottomPadding = bottom, content = footer)
                }
            }
        }
    }
}

@Composable
private fun TextEditor(draft: SendDraft, height: Dp) {
    val context = LocalContext.current
    val colors = MaterialTheme.colorScheme
    val fieldLimit = (height - 420.dp).coerceAtLeast(56.dp)
    val interaction = remember { MutableInteractionSource() }
    val focused by interaction.collectIsFocusedAsState()
    fun paste() {
        try {
            draft.paste(context.clipboardText())
        } catch (_: InlineTextTooLong) {
            draft.error = msg(R.string.inline_text_limit)
        }
    }
    Column(verticalArrangement = Arrangement.spacedBy(((height - 440.dp) / 12).coerceIn(0.dp, 12.dp))) {
        Surface(shape = RoundedCornerShape(20.dp), color = colors.surfaceContainer,
            border = if (focused) BorderStroke(1.dp, colors.outline) else null) {
            Column {
                TextField(value = draft.input, onValueChange = draft::edit,
                    modifier = Modifier.fillMaxWidth().heightIn(max = fieldLimit),
                    interactionSource = interaction, minLines = 3, maxLines = 7,
                    placeholder = { Text(tr(R.string.input_text)) },
                    colors = TextFieldDefaults.colors(
                        focusedContainerColor = Color.Transparent, unfocusedContainerColor = Color.Transparent,
                        focusedIndicatorColor = Color.Transparent, unfocusedIndicatorColor = Color.Transparent
                    ))
                Row(Modifier.fillMaxWidth().padding(horizontal = 4.dp),
                    horizontalArrangement = Arrangement.SpaceBetween) {
                    TextButton(onClick = ::paste) {
                        Icon(painterResource(R.drawable.ic_clipboard), null, Modifier.size(18.dp))
                        Spacer(Modifier.width(6.dp))
                        Text(tr(R.string.paste))
                    }
                    if (draft.input.text.isNotEmpty()) {
                        TextButton(onClick = { draft.edit(TextFieldValue()) }) { Text(tr(R.string.clear)) }
                    }
                }
            }
        }
        draft.error?.let {
            Text(it.render(), Modifier.semantics { liveRegion = LiveRegionMode.Polite },
                style = MaterialTheme.typography.bodySmall, color = colors.error)
        }
        FlowRow(Modifier.fillMaxWidth().selectableGroup(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            TextDeliveryOption(tr(R.string.desktop_clipboard), tr(R.string.replace_contents), draft.clipboard) {
                draft.switchTo(SendKind.Text, copy = true)
            }
            val detail = if (draft.clipboard) tr(R.string.multiple_recipients) else SendSource.Text.NAME
            TextDeliveryOption(tr(R.string.txt_file), detail, !draft.clipboard) {
                draft.switchTo(SendKind.Text, copy = false)
            }
        }
    }
}

@Composable
private fun RowScope.TextDeliveryOption(title: String, detail: String, selected: Boolean, onClick: () -> Unit) {
    Row(Modifier.weight(1f).widthIn(min = deliveryOptionWidth).clip(RoundedCornerShape(16.dp))
        .selectable(selected, role = Role.RadioButton, onClick = onClick)
        .heightIn(min = 64.dp).padding(horizontal = 10.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        RadioButton(selected, onClick = null)
        Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(title, style = MaterialTheme.typography.labelLarge)
            Text(detail, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}
