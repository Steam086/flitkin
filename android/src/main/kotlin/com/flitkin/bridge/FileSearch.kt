package com.flitkin.bridge

import android.content.Context
import android.net.Uri
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.sync.withPermit

internal class LocalFileIndex(trees: List<Uri>) {
    val sources = trees.associateWith { MutableStateFlow<NameIndex?>(NameIndex()) }

    suspend fun build(app: Context) {
        val budget = LocalScanBudget()
        for ((tree, source) in sources) {
            val index = source.value ?: continue
            try {
                val complete = scanLocalFolder(app, tree, null, budget, index::append)
                index.finish(if (complete) null else msg(R.string.scan_incomplete))
            } catch (e: Exception) {
                currentCoroutineContext().ensureActive()
                source.value = null
            }
        }
    }

    suspend fun validate(app: Context) = withContext(Dispatchers.IO) {
        for ((tree, source) in sources) {
            ensureActive()
            if (source.value == null) continue
            try { PrivateFolders.checkAccess(app, tree) }
            catch (e: Exception) {
                ensureActive()
                source.value = null
            }
        }
    }
}

internal fun remoteFolderSearch(peer: Computer, root: FolderItem, scope: String, route: String, provider: Boolean,
                                sorted: ReadSorted?, readSearch: (suspend (String, Int, Boolean) -> FolderPage)? = null): FolderSearch {
    val tail = route == "Tailscale"
    return FolderSearch(scope, route, sorted,
        stream = if (readSearch != null) null else { sink, accepted ->
            FolderCall(peer, scope, tree = sink, treeAccepted = accepted, treeRoute = route, listingTail = tail).run()
        },
        find = { parent, name -> FolderCall(peer, parent, find = name, listingTail = tail).run() },
        provider = if (!provider || readSearch != null) null else { query ->
            checkNotNull(FolderCall(peer, scope, search = query, treeRoute = route, listingTail = tail).run().matches)
        },
        verify = if (readSearch != null) null else {
            {
                val roots = FolderCall(peer, listingTail = tail).run()
                if (roots.route != route || root !in roots.items) throw FolderError(msg(R.string.refresh_share_route))
            }
        }) { id, start -> readSearch?.invoke(id, start, tail) ?: FolderCall(peer, id, start, listingTail = tail).run() }
}

internal data class SearchDestination(val path: List<FolderLocation>, val page: FolderPage?, val name: String,
                                      val action: SearchAction = SearchAction.LOCATE)

internal fun SearchLocation.destination(root: FolderItem, route: String, name: String, action: SearchAction,
                                        base: List<FolderLocation> = listOf(FolderLocation(root.id, root.name, tail = route == "Tailscale"))): SearchDestination {
    val path = base + directories.map { FolderLocation(it.id, it.name, tail = route == "Tailscale") }
    val target = if (page == null) path else path.dropLast(1) + FolderLocation(path.last().id, path.last().name,
        offset, index, token = page.token, tail = page.route == "Tailscale", legacy = base.last().legacy || page.token.isEmpty())
    return SearchDestination(target, page, name, action)
}

internal class RemoteFileResults(val root: FolderItem, val route: String, private val search: FolderSearch,
                                 val rows: List<SearchName>) {
    suspend fun resolve(hit: SearchName, order: FolderOrder, action: SearchAction = SearchAction.DEFAULT): SearchDestination {
        require(hit in rows && root.access != FolderAccess.DROP)
        search.validate()
        val location = search.locate(hit, order, showParent = action == SearchAction.LOCATE)
        return location.destination(root, route, hit.name, if (action == SearchAction.DEFAULT) location.placeAction() else action)
    }
}

internal data class DeviceResults(val folders: List<RemoteFileResults>, val partial: Boolean) {
    suspend fun validate(peer: Computer) {
        val route = folders.firstOrNull()?.route ?: return
        val current = FolderCall(peer, listingTail = route == "Tailscale").run()
        if (route != current.route || folders.any { it.root !in current.items })
            throw FolderError(msg(R.string.refresh_share_route))
    }
}

internal suspend fun searchDevice(peer: Computer, query: String, roots: FolderPage,
                                  create: (FolderItem) -> FolderSearch = { root ->
                                      val sorted: ReadSorted = { id, offset, order, tail ->
                                          FolderCall(peer, id, offset, sorted = order, listingTail = tail).run()
                                      }
                                      remoteFolderSearch(peer, root, root.id, roots.route, roots.providerSearch,
                                          sorted.takeIf { root.id.startsWith(SORT_PREFIX) })
                                  }): DeviceResults {
    require(peer.permanent && query.trim().removePrefix("?").isNotBlank() && query.encodeToByteArray().size <= SEARCH_QUERY_BYTES)
    val folders = mutableListOf<RemoteFileResults>()
    var partial = roots.more
    var remaining = SEARCH_RESULT_LIMIT
    for (root in roots.items) {
        currentCoroutineContext().ensureActive()
        if (!root.directory || root.access == FolderAccess.DROP) continue
        if (remaining == 0) {
            partial = true
            break
        }
        val search = create(root)
        lateinit var index: NameIndex
        search.request(query, refresh = false) { index = it }
        val matches = index.completed(query)
        val rows = matches.results.rows.take(remaining)
        remaining -= rows.size
        if (matches.progress.failure != null || matches.results.total > rows.size) partial = true
        // Keep the resolver, not an entire fallback tree per share.
        search.invalidate()
        folders.add(RemoteFileResults(root, roots.route, search, rows))
    }
    return DeviceResults(folders, partial)
}

internal class FileSearchTasks {
    private val devices = Semaphore(2)
    private val fallback = Mutex()

    suspend fun search(peer: Computer, query: String, read: suspend (Computer) -> FolderPage): DeviceResults {
        delay(300)
        return devices.withPermit {
            withTimeout(TREE_TIMEOUT_MS) {
                val roots = read(peer)
                withContext(Dispatchers.Default) {
                    // Only one full fallback index can occupy the phone's search budget.
                    val results = if (roots.providerSearch) searchDevice(peer, query, roots)
                    else fallback.withLock { searchDevice(peer, query, roots) }
                    results.also { it.validate(peer) }
                }
            }
        }
    }
}
