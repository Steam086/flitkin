package com.flitkin.bridge

import android.content.ActivityNotFoundException
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ResolveInfo
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Velocity
import androidx.compose.ui.unit.dp
import androidx.core.content.edit
import androidx.core.graphics.drawable.toBitmap
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

private const val PLAYER = "videoPlayer"
private const val BUILT_IN = "builtInSharedVideo"

internal val Context.prefersBuiltInPlayer: Boolean
    get() = folderDisplay.run { getBoolean(BUILT_IN, !contains(PLAYER)) }

internal fun Context.rememberBuiltInPlayer() {
    folderDisplay.edit {
        putBoolean(BUILT_IN, true)
        putBoolean("choosePlayer", false)
    }
}

private class ViewerScope(val key: String, @param:androidx.annotation.StringRes val description: Int) {
    fun saved(context: Context) = context.folderDisplay.getString(key, null)?.let(ComponentName::unflattenFromString)
}

private fun Intent.viewerScope(): ViewerScope? {
    val mime = type ?: return null
    return when {
        mime == "application/octet-stream" || '*' in mime || '/' !in mime -> null
        mime.startsWith("video/") -> ViewerScope(PLAYER, R.string.player_scope)
        mime.startsWith("image/") -> ViewerScope("viewer:image", R.string.image_app_scope)
        mime.startsWith("audio/") -> ViewerScope("viewer:audio", R.string.audio_app_scope)
        else -> ViewerScope("viewer:$mime", R.string.file_app_scope)
    }
}

internal data class AppChoice(val component: ComponentName?, val save: Boolean, val builtIn: Boolean = false)

private fun Context.viewers(view: Intent) = packageManager.queryIntentActivities(view, PackageManager.MATCH_DEFAULT_ONLY)
    .filter {
        val activity = it.activityInfo
        activity.exported && activity.enabled && activity.packageName != packageName &&
            (activity.permission == null || checkSelfPermission(activity.permission) == PackageManager.PERMISSION_GRANTED)
    }
    .associateBy { ComponentName(it.activityInfo.packageName, it.activityInfo.name) }

internal fun Context.openInApp(view: Intent, choice: AppChoice? = null,
                               folderVideo: Boolean = view.data?.authority == videoAuthority,
                               playlist: ((Intent) -> Unit)? = null) {
    fun launch(request: Intent) {
        if (playlist != null) playlistTarget(request)?.let { target ->
            val explicit = Intent(request).setComponent(target)
            playlist(explicit)
            startActivity(explicit)
            return
        }
        startActivity(request)
    }
    val scope = view.viewerScope()
    val target = if (choice == null) scope?.saved(this) else choice.component
    if (target != null && target in viewers(view)) {
        try {
            launch(Intent(view).setComponent(target))
        } catch (e: ActivityNotFoundException) {
            if (choice != null) throw e
            startActivity(view)
        }
    } else {
        if (choice?.component != null) throw ActivityNotFoundException()
        launch(view)
    }
    if (choice?.save == true && scope != null) folderDisplay.edit {
        if (target == null) remove(scope.key) else putString(scope.key, target.flattenToString())
        if (scope.key == PLAYER) {
            putBoolean("choosePlayer", false)
            if (folderVideo) putBoolean(BUILT_IN, false)
        }
    }
}

private class ViewerApp(val component: ComponentName, val label: String, val info: ResolveInfo)

internal class FileAppPicker(private val context: Context) {
    private class Request(val scope: ViewerScope?, val saved: ComponentName?, apps: List<ViewerApp>,
                          val systemResolved: Boolean, val builtIn: Boolean?, val launch: (AppChoice?) -> Unit) {
        val rows = (if (systemResolved) listOf(null) + apps else apps).sortedByDescending { it?.component == saved }
        private val byLabel = apps.groupBy { it.label }

        fun detail(app: ViewerApp): String? {
            val matches = byLabel.getValue(app.label)
            if (matches.size == 1) return null
            val pkg = app.component.packageName
            return if (matches.any { it !== app && it.component.packageName == pkg })
                app.component.flattenToShortString() else pkg
        }
    }

    private var request by mutableStateOf<Request?>(null)
    val showing get() = request != null

    fun open(view: Intent, choose: Boolean, offerBuiltIn: Boolean = false, launch: (AppChoice?) -> Unit) {
        if (showing) return
        val scope = view.viewerScope()
        val shared = offerBuiltIn && scope?.key == PLAYER
        val builtIn = if (shared) context.prefersBuiltInPlayer else null
        if (!choose) {
            launch(if (builtIn == true) AppChoice(null, false, builtIn = true) else null)
            return
        }
        val viewers = context.viewers(view)
        val saved = scope?.saved(context)?.takeIf { it in viewers && builtIn != true }
        if (!shared && viewers.isEmpty()) {
            launch(AppChoice(null, false))
            return
        }
        val apps = viewers.map { (component, info) ->
            ViewerApp(component, info.loadLabel(context.packageManager).toString(), info)
        }
        request = Request(scope, saved, apps, view.resolveActivity(context.packageManager) in viewers, builtIn, launch)
    }

    @Composable fun Sheet() {
        val pending = request ?: return
        var selected by remember(pending) { mutableStateOf(pending.saved) }
        var builtIn by remember(pending) { mutableStateOf(pending.builtIn == true) }
        val canOpen = builtIn || selected != null || pending.systemResolved
        fun finish(save: Boolean) {
            if (request !== pending) return
            request = null
            pending.launch(AppChoice(selected, save, builtIn))
        }
        val height = LocalWindowInfo.current.containerDpSize.height
        BridgeSheet(onDismiss = { request = null }) {
            Column(Modifier.fillMaxWidth().heightIn(max = (height * .75f).coerceIn(420.dp, 640.dp))
                .padding(horizontal = 22.dp).padding(bottom = 12.dp)) {
                TaskSheetHeader(tr(R.string.open_with_title), { request = null })
                pending.scope?.let {
                    Text(tr(it.description), style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                LazyColumn(Modifier.weight(1f, fill = false).selectableGroup()
                    .nestedScroll(remember { ViewerScroll() }), contentPadding = PaddingValues(vertical = 8.dp)) {
                    if (pending.builtIn != null) item("builtIn") {
                        ViewerRow(null, builtIn, builtIn = true) { selected = null; builtIn = true }
                    }
                    items(pending.rows, key = { it?.component ?: "system" }) { app ->
                        ViewerRow(app, !builtIn && selected == app?.component, app?.let(pending::detail)) {
                            selected = app?.component
                            builtIn = false
                        }
                    }
                }
                HorizontalDivider(color = MaterialTheme.colorScheme.outlineVariant)
                FlowRow(Modifier.fillMaxWidth().padding(top = 8.dp),
                    horizontalArrangement = Arrangement.spacedBy(10.dp, Alignment.End)) {
                    if (pending.scope == null) {
                        Button({ finish(false) }, enabled = canOpen) { Text(tr(R.string.open_file)) }
                    } else {
                        if (!pending.systemResolved && pending.saved != null) {
                            TextButton({
                                context.folderDisplay.edit {
                                    remove(pending.scope.key)
                                    if (pending.builtIn != null) putBoolean(BUILT_IN, false)
                                }
                                request = null
                            }) { Text(tr(R.string.use_system_next_time)) }
                        }
                        TextButton({ finish(false) }, enabled = canOpen) { Text(tr(R.string.open_once)) }
                        Button({ finish(true) }, enabled = canOpen) { Text(tr(R.string.set_default_app)) }
                    }
                }
            }
        }
    }
}

private class ViewerScroll : NestedScrollConnection {
    private var scrolled = false

    override fun onPostScroll(consumed: Offset, available: Offset, source: NestedScrollSource): Offset {
        if (source != NestedScrollSource.UserInput) return Offset.Zero
        if (consumed.y != 0f) scrolled = true
        return if (scrolled && available.y > 0f) Offset(0f, available.y) else Offset.Zero
    }

    override suspend fun onPostFling(consumed: Velocity, available: Velocity): Velocity {
        val absorb = scrolled && available.y > 0f
        scrolled = false
        return if (absorb) Velocity(0f, available.y) else Velocity.Zero
    }
}

@Composable
private fun ViewerRow(app: ViewerApp?, checked: Boolean, detail: String? = null,
                      builtIn: Boolean = false, select: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    Row(Modifier.fillMaxWidth().clip(MaterialTheme.shapes.large)
        .background(if (checked) colors.primaryContainer else colors.surface)
        .selectable(checked, role = Role.RadioButton, onClick = select)
        .heightIn(min = 60.dp).padding(horizontal = 12.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
        if (builtIn) Icon(painterResource(R.drawable.ic_play), null, Modifier.size(40.dp).padding(6.dp), tint = colors.tertiary)
        else ViewerIcon(app)
        Column(Modifier.weight(1f)) {
            Text(app?.label ?: tr(if (builtIn) R.string.built_in_player else R.string.system_default), style = MaterialTheme.typography.titleMedium,
                color = if (checked) colors.onPrimaryContainer else colors.onSurface,
                maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (detail != null) Text(detail, style = MaterialTheme.typography.bodySmall,
                color = colors.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
        }
        RadioButton(checked, onClick = null, colors = RadioButtonDefaults.colors(selectedColor = colors.tertiary))
    }
}

@Composable
private fun ViewerIcon(app: ViewerApp?) {
    val size = 40.dp
    val pixels = with(LocalDensity.current) { size.roundToPx() }
    val pm = LocalContext.current.packageManager
    val icon by produceState<ImageBitmap?>(null, app, pixels) {
        if (app != null) value = withContext(Dispatchers.IO) {
            try {
                app.info.loadIcon(pm)?.toBitmap(pixels, pixels)?.asImageBitmap()
            } catch (_: RuntimeException) {
                null
            }
        }
    }
    val bitmap = icon
    if (bitmap != null) {
        Image(bitmap, null, Modifier.size(size))
    } else {
        val symbol = if (app == null) R.drawable.ic_settings else R.drawable.ic_open_with
        Icon(painterResource(symbol), null, Modifier.size(size)
            .background(MaterialTheme.colorScheme.surfaceContainer, CircleShape).padding(8.dp),
            tint = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
internal fun OpenWithButton(openWith: () -> Unit) {
    IconButton(openWith) { Icon(painterResource(R.drawable.ic_open_with), tr(R.string.open_with)) }
}

@Composable
internal fun rememberFileAppPicker(key: Any = Unit): FileAppPicker {
    val context = LocalContext.current
    val picker = remember(context, key) { FileAppPicker(context) }
    picker.Sheet()
    return picker
}
