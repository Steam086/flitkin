package com.flitkin.bridge

import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.ensureActive

@Composable
internal fun EntryDetails(row: SearchName, location: String, action: String, dismiss: () -> Unit, open: () -> Unit,
                          extra: (@Composable () -> Unit)? = null) {
    TaskListSheet(tr(if (row.directory) R.string.folder_details else R.string.file_details), dismiss) {
        item {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Text(row.name, style = MaterialTheme.typography.titleMedium)
                DeviceFact(tr(R.string.location), location)
                if (!row.directory) DeviceFact(tr(R.string.size), formatSize(row.size))
                if (row.modified > 0) DeviceFact(tr(R.string.modified), DisplayDate.MODIFIED_TIME.format(row.modified))
                Button({ dismiss(); open() }, Modifier.fillMaxWidth()) { Text(action) }
                extra?.invoke()
            }
        }
    }
}

@Composable
internal fun FolderInfoSheet(
    item: FolderItem, parent: String, device: String, access: FolderAccess, tail: Boolean,
    directories: FolderDirectoryCache, reader: FolderReader, dismiss: () -> Unit,
    invalidated: (UiMessage) -> Unit, favorite: FolderFavorite?, open: () -> Unit
) {
    val target = FolderLocation(item.id, item.name, tail = tail)
    val saved = remember(item) { directories.find(item.id, tail)?.takeIf { it.window.fresh } }
    var result by remember(item) { mutableStateOf(saved?.window) }
    var failure by remember(item) { mutableStateOf<UiMessage?>(null) }
    LaunchedEffect(item) {
        if (saved != null) return@LaunchedEffect
        directories.invalidate(item.id)
        try {
            val window = reader.load(target)
            directories.save(target, window)
            result = window
        } catch (e: CancellationException) {
            throw e
        } catch (e: DirectoryUnavailable) {
            Diagnostics.warn(LogEvent.SHARE_LOAD, e)
            failure = if (e.status == SORT_LIMIT) msg(R.string.count_limit) else msg(R.string.folder_changed)
        } catch (e: Exception) {
            ensureActive()
            Diagnostics.warn(LogEvent.SHARE_LOAD, e)
            if (e is FolderError && e.invalidated) invalidated(e.detail)
            else failure = (e as? FolderError)?.detail ?: msg(R.string.count_failed)
        }
    }

    TaskListSheet(tr(R.string.folder_details), dismiss) {
        item {
            Text(item.name, style = MaterialTheme.typography.titleMedium)
            Spacer(Modifier.height(12.dp))
            val window = result
            val count = window?.itemCount(saved?.location?.offset ?: 0)
            Text(when {
                count != null -> qty(R.plurals.items_count, count)
                window != null -> tr(R.string.count_paging)
                else -> failure?.render() ?: tr(R.string.counting)
            }, Modifier.semantics { liveRegion = LiveRegionMode.Polite },
                style = MaterialTheme.typography.titleLarge, color = MaterialTheme.colorScheme.primary)
            Text(tr(R.string.count_scope), style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
            HorizontalDivider(Modifier.padding(vertical = 16.dp))
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(tr(R.string.location_value, parent))
                Text(tr(R.string.device_value, device))
                Text(tr(R.string.access_value, access.label))
                if (item.modified > 0) Text(tr(R.string.modified_value, DisplayDate.MODIFIED_TIME.format(item.modified)))
            }
            Spacer(Modifier.height(20.dp))
            if (favorite != null) OutlinedButton({ dismiss(); favorite.toggle() }, enabled = window != null || favorite.saved,
                modifier = Modifier.fillMaxWidth()) { Text(favorite.label) }
            Button(open, enabled = window != null || failure != null, modifier = Modifier.fillMaxWidth()) {
                Text(tr(R.string.open_folder))
            }
        }
    }
}
