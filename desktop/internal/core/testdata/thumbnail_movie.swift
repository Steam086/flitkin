import AVFoundation
import Foundation

let writer = try AVAssetWriter(outputURL: URL(fileURLWithPath: CommandLine.arguments[1]), fileType: .mp4)
let input = AVAssetWriterInput(mediaType: .video, outputSettings: [
    AVVideoCodecKey: AVVideoCodecType.h264, AVVideoWidthKey: 640, AVVideoHeightKey: 360
])
let adaptor = AVAssetWriterInputPixelBufferAdaptor(assetWriterInput: input, sourcePixelBufferAttributes: [
    kCVPixelBufferPixelFormatTypeKey as String: kCVPixelFormatType_32BGRA,
    kCVPixelBufferWidthKey as String: 640, kCVPixelBufferHeightKey as String: 360
])
if CommandLine.arguments.count > 2 {
    let artwork = AVMutableMetadataItem()
    artwork.identifier = .iTunesMetadataCoverArt
    artwork.dataType = kCMMetadataBaseDataType_JPEG as String
    artwork.value = try NSData(contentsOfFile: CommandLine.arguments[2], options: [])
    writer.metadata = [artwork]
}
writer.add(input)
guard writer.startWriting(), let pool = adaptor.pixelBufferPool else { exit(1) }
writer.startSession(atSourceTime: .zero)
let deadline = ContinuousClock.now + .seconds(5)
for (time, value) in [(0, 0), (4, 255), (6, 128)] {
    var pixel: CVPixelBuffer?
    guard CVPixelBufferPoolCreatePixelBuffer(nil, pool, &pixel) == kCVReturnSuccess, let pixel else { exit(1) }
    CVPixelBufferLockBaseAddress(pixel, [])
    memset(CVPixelBufferGetBaseAddress(pixel), Int32(value), CVPixelBufferGetDataSize(pixel))
    CVPixelBufferUnlockBaseAddress(pixel, [])
    while !input.isReadyForMoreMediaData {
        guard writer.status == .writing, ContinuousClock.now < deadline else { exit(1) }
        try await Task.sleep(for: .milliseconds(1))
    }
    guard adaptor.append(pixel, withPresentationTime: CMTime(value: Int64(time), timescale: 10)) else { exit(1) }
}
writer.endSession(atSourceTime: CMTime(value: 1, timescale: 1))
input.markAsFinished()
await writer.finishWriting()
guard writer.status == .completed else { exit(1) }
