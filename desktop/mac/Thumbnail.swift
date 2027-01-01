import AppKit
import AVFoundation
import Foundation
import ImageIO
import UniformTypeIdentifiers

private let edge = Int(CommandLine.arguments.dropFirst().first ?? "") ?? 0
guard CommandLine.arguments.count >= 3,
      let limit = [320: 12, 1280: 3, 2048: 1][edge],
      CommandLine.arguments.count <= limit + 2 else { exit(1) }

private struct Metadata {
    var width: UInt32 = 0
    var height: UInt32 = 0
    var duration: UInt64 = 0
    var status: UInt32 = 4
}

private struct Source {
    let fd: Int32
    let size: Int64
    let ext: String

    init?(_ descriptor: Int32, _ ext: String) {
        var info = stat()
        guard fstat(descriptor, &info) == 0, info.st_mode & S_IFMT == S_IFREG, info.st_flags & UInt32(SF_DATALESS) == 0,
              (12...(64 << 30)).contains(info.st_size) else { return nil }
        self.fd = descriptor
        self.size = info.st_size
        self.ext = ext
    }

    func read(at offset: Int64, count: Int) -> Data? {
        guard count > 0, offset >= 0, offset <= size - Int64(count) else { return nil }
        var data = Data(count: count)
        let n = data.withUnsafeMutableBytes { pread(fd, $0.baseAddress, count, offset) }
        return n == count ? data : nil
    }

    func photo(_ metadata: inout Metadata) -> CGImage? {
        guard size <= 32 << 20, let data = read(at: 0, count: Int(size)) else { return nil }
        switch ext {
        case "jpg", "jpeg": guard data.starts(with: [0xff, 0xd8, 0xff]) else { return nil }
        case "png": guard data.starts(with: [137, 80, 78, 71, 13, 10, 26, 10]) else { return nil }
        case "webp": guard data.starts(with: "RIFF".utf8), data[8..<12].elementsEqual("WEBP".utf8) else { return nil }
        case "gif": guard data.starts(with: "GIF8".utf8) else { return nil }
        case "avif", "heic", "heif": guard data[4..<8].elementsEqual("ftyp".utf8) else { return nil }
        default: return nil
        }
        let options = [kCGImageSourceShouldCache: false] as CFDictionary
        guard let source = CGImageSourceCreateWithData(data as CFData, options),
              let type = CGImageSourceGetType(source) as String?,
              ["public.jpeg", "public.png", "org.webmproject.webp", "com.compuserve.gif",
               "public.heic", "public.heif", "public.avif"].contains(type),
              let info = CGImageSourceCopyPropertiesAtIndex(source, 0, options) as? [CFString: Any],
              let w = info[kCGImagePropertyPixelWidth] as? Int,
              let h = info[kCGImagePropertyPixelHeight] as? Int else { return nil }
        guard (1...24576).contains(w), (1...24576).contains(h), w*h <= 64_000_000 else {
            metadata.status = 6
            return nil
        }
        let swap = (5...8).contains(info[kCGImagePropertyOrientation] as? Int ?? 1)
        metadata.width = UInt32(swap ? h : w)
        metadata.height = UInt32(swap ? w : h)
        return CGImageSourceCreateThumbnailAtIndex(source, 0, [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: edge
        ] as CFDictionary)
    }

    func embeddedCover(_ asset: AVAsset) async -> CGImage? {
        guard let items = try? await asset.load(.commonMetadata),
              let item = items.first(where: { $0.commonKey == .commonKeyArtwork }),
              let data = try? await item.load(.dataValue), data.count <= 4 << 20,
              let source = CGImageSourceCreateWithData(data as CFData, nil),
              let type = CGImageSourceGetType(source) as String?, ["public.jpeg", "public.png"].contains(type),
              let info = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any],
              let w = info[kCGImagePropertyPixelWidth] as? Int, let h = info[kCGImagePropertyPixelHeight] as? Int,
              (1...8192).contains(w), (1...8192).contains(h), w*h <= 16_000_000 else { return nil }
        return CGImageSourceCreateThumbnailAtIndex(source, 0, [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: edge
        ] as CFDictionary)
    }

    func cachedCover() -> CGImage? {
        var info = stat()
        guard fstat(fd, &info) == 0, info.st_nlink > 0, info.st_flags & UInt32(SF_DATALESS) == 0 else { return nil }
        // The thumbnail dictionary can outlive in-place edits. Only trust an initial write generation.
        var attrs = attrlist()
        attrs.bitmapcount = UInt16(ATTR_BIT_MAP_COUNT)
        attrs.commonattr = attrgroup_t(ATTR_CMN_GEN_COUNT)
        var generation: [UInt32] = [0, 0]
        guard fgetattrlist(fd, &attrs, &generation, 8, UInt32(FSOPT_ATTR_CMN_EXTENDED)) == 0,
              generation[0] == 8, generation[1] == 2 else { return nil }
        // Look up the pinned inode, not a replaceable pathname. QLThumbnailGenerator can generate on a miss.
        let path = "/.vol/\(info.st_dev)/\(info.st_ino)"
        var check = stat()
        guard lstat(path, &check) == 0, check.st_dev == info.st_dev, check.st_ino == info.st_ino else { return nil }
        let url = NSURL(fileURLWithPath: path, isDirectory: false)
        var value: AnyObject?
        try? url.getResourceValue(&value, forKey: .thumbnailDictionaryKey)
        let images = value as? [String: NSImage]
        return images?.values.first?.cgImage(forProposedRect: nil, context: nil, hints: nil)
    }

    func movie(_ metadata: inout Metadata) async -> Bool {
        guard let header = read(at: 0, count: 12) else { return false }
        switch ext {
        case "mp4", "m4v", "mov":
            let atom = String(decoding: header[4..<8], as: UTF8.self)
            guard ["ftyp", "moov", "wide", "free", "mdat"].contains(atom) else { return false }
        case "mkv", "webm":
            guard header.starts(with: [0x1a, 0x45, 0xdf, 0xa3]) else { return false }
        default: return false
        }
        let reader = MovieReader(self)
        let asset = AVURLAsset(url: reader.url, options: [
            AVURLAssetReferenceRestrictionsKey: AVAssetReferenceRestrictions.forbidAll.rawValue,
            AVURLAssetShouldSupportAliasDataReferencesKey: false
        ])
        asset.resourceLoader.setDelegate(reader, queue: DispatchQueue(label: "com.flitkin.thumbnail.reader"))
        defer {
            asset.cancelLoading()
            withExtendedLifetime(reader) {}
        }
        do {
            guard let track = try await asset.loadTracks(withMediaType: .video).first else { return false }
            let size = try await track.load(.naturalSize)
            guard size.width > 0, size.height > 0, size.width <= 8192, size.height <= 8192,
                  size.width * size.height <= 36_000_000 else {
                metadata.status = 6
                return false
            }
            if let transform = try? await track.load(.preferredTransform) {
                let display = CGRect(origin: .zero, size: size).applying(transform)
                if (1...8192).contains(display.width), (1...8192).contains(display.height),
                   display.width * display.height <= 36_000_000 {
                    metadata.width = UInt32(display.width.rounded())
                    metadata.height = UInt32(display.height.rounded())
                }
            }
            let duration = (try? await asset.load(.duration).seconds) ?? 0
            if duration.isFinite && duration > 0 && duration < 9e12 {
                metadata.duration = UInt64((duration * 1000).rounded())
            }
            // Cover requests precede timestamps in milliseconds. -1 advances the batch.
            var ready = metadata
            ready.status = 254
            send(pixels(nil, ready))
            lazy var generator: AVAssetImageGenerator = {
                let generator = AVAssetImageGenerator(asset: asset)
                generator.appliesPreferredTrackTransform = true
                generator.maximumSize = CGSize(width: edge, height: edge)
                return generator
            }()
            while let line = readLine(), let ms = Int64(line), ms != -1 {
                if ms == -2 {
                    send(pixels(await embeddedCover(asset), metadata))
                    continue
                }
                if ms == -3 {
                    send(pixels(cachedCover(), metadata, cached: true))
                    continue
                }
                guard ms >= 0 else { exit(1) }
                let at = CMTime(value: ms, timescale: 1000)
                let image = try? await generator.image(at: at).image
                send(pixels(image, metadata))
                generator.requestedTimeToleranceBefore = .zero
                generator.requestedTimeToleranceAfter = .zero
            }
            return true
        } catch {
            return false
        }
    }
}

// Serve AVFoundation from the verified descriptor, never by path.
private final class MovieReader: NSObject, AVAssetResourceLoaderDelegate {
    let file: Source
    let url: URL
    private var left = 24 << 20
    private var requests = 4096

    init(_ file: Source) {
        self.file = file
        self.url = URL(string: "flitkin-thumbnail://local.invalid/\(file.fd).\(file.ext)")!
    }

    func resourceLoader(_ loader: AVAssetResourceLoader,
                        shouldWaitForLoadingOfRequestedResource request: AVAssetResourceLoadingRequest) -> Bool {
        guard request.request.url == url, requests > 0 else { return false }
        requests -= 1
        if let info = request.contentInformationRequest {
            guard let type = UTType(filenameExtension: file.ext)?.identifier,
                  info.allowedContentTypes?.contains(type) != false else { return false }
            info.contentType = type
            info.contentLength = file.size
            info.isByteRangeAccessSupported = true
            info.isEntireLengthAvailableOnDemand = true
        }
        if let data = request.dataRequest {
            let start = data.requestedOffset
            guard start >= 0, start <= file.size, data.requestedLength >= 0 else { return false }
            let end = data.requestsAllDataToEndOfResource ? file.size :
                start + min(file.size - start, Int64(data.requestedLength))
            var offset = data.currentOffset
            guard offset >= start, offset <= end else { return false }
            while offset < end && !request.isCancelled {
                let count = min(Int(end - offset), 256 << 10, left)
                guard let chunk = file.read(at: offset, count: count) else {
                    request.finishLoading(with: URLError(.cannotDecodeContentData))
                    return true
                }
                data.respond(with: chunk)
                left -= count
                offset += Int64(count)
            }
        }
        if !request.isCancelled { request.finishLoading() }
        return true
    }
}

private func pixels(_ image: CGImage?, _ metadata: Metadata, cached: Bool = false) -> Data {
    let header = 28
    var skip = Data(count: header)
    skip.withUnsafeMutableBytes { (bytes: UnsafeMutableRawBufferPointer) in
        bytes.storeBytes(of: metadata.width.bigEndian, toByteOffset: 8, as: UInt32.self)
        bytes.storeBytes(of: metadata.height.bigEndian, toByteOffset: 12, as: UInt32.self)
        bytes.storeBytes(of: metadata.duration.bigEndian, toByteOffset: 16, as: UInt64.self)
        bytes.storeBytes(of: metadata.status.bigEndian, toByteOffset: 24, as: UInt32.self)
    }
    let limit = cached ? 4096 : edge
    guard let image, (1...limit).contains(image.width), (1...limit).contains(image.height),
          let color = CGColorSpace(name: CGColorSpace.sRGB) else { return skip }
    let longest = max(edge, image.width, image.height)
    let w = max(1, image.width * edge / longest), h = max(1, image.height * edge / longest)
    var out = skip
    out.count = header + 4*w*h
    let ok = out.withUnsafeMutableBytes { (bytes: UnsafeMutableRawBufferPointer) -> Bool in
        guard let base = bytes.baseAddress, let context = CGContext(
            data: base.advanced(by: header), width: w, height: h, bitsPerComponent: 8,
            bytesPerRow: w*4, space: color,
            bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue | CGBitmapInfo.byteOrder32Big.rawValue
        ) else { return false }
        bytes.storeBytes(of: UInt32(0), toByteOffset: 24, as: UInt32.self)
        bytes.storeBytes(of: UInt32(w).bigEndian, as: UInt32.self)
        bytes.storeBytes(of: UInt32(h).bigEndian, toByteOffset: 4, as: UInt32.self)
        let rect = CGRect(x: 0, y: 0, width: w, height: h)
        context.setFillColor(gray: 1, alpha: 1)
        context.fill(rect)
        context.draw(image, in: rect)
        return true
    }
    return ok ? out : skip
}

private func send(_ data: Data) {
    do {
        try FileHandle.standardOutput.write(contentsOf: data)
    } catch {
        exit(1)
    }
}

for (index, ext) in CommandLine.arguments.dropFirst(2).enumerated() {
    var metadata = Metadata()
    let source = Source(Int32(index + 3), ext)
    switch ext {
    case "mp4", "m4v", "mov", "mkv", "webm":
        if await source?.movie(&metadata) != true { send(pixels(nil, metadata)) }
    default:
        autoreleasepool {
            let image = source?.photo(&metadata)
            send(pixels(image, metadata))
        }
    }
}
