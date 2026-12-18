import Foundation
import Nuke
import UIKit

/// The cache key includes the credential space and owner. Only paths built
/// from typed media references reach the authenticated Go transport.
struct LeverMedia: Hashable, Sendable {
    enum Kind { case attachment, avatar }
    private static let allowedCharacters = CharacterSet(charactersIn: "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_")
    let path: String
    init?(space: String?, device: String, kind: Kind, id: String) {
        let allowed = Self.allowedCharacters
        guard let space, !space.isEmpty, !device.isEmpty, !id.isEmpty,
              space.unicodeScalars.allSatisfy(allowed.contains),
              device.unicodeScalars.allSatisfy(allowed.contains),
              id.unicodeScalars.allSatisfy(allowed.contains) else { return nil }
        let resource = kind == .attachment ? "nodes/\(device)/attachments/\(id)" : "avatars/\(device)/\(id)"
        path = "/api/spaces/\(space)/\(resource)"
    }

    var originalRequest: ImageRequest { ImageRequest(id: path, data: { try await LeverBridge.shared.fetchBinary(path) }) }

    func request(maxPixels: CGFloat) -> ImageRequest {
        var request = originalRequest
        request.thumbnail = .init(maxPixelSize: maxPixels)
        return request
    }
}

final class LeverImagePipeline {
    let pipeline: ImagePipeline
    private let disk: DataCache?

    init() {
        let cache = try? DataCache(name: "LeverMediaCache")
        cache?.sizeLimit = 200 * 1024 * 1024
        disk = cache
        pipeline = ImagePipeline {
            $0.imageCache = ImageCache(costLimit: 60 * 1024 * 1024)
            $0.dataCache = cache
            $0.dataCachePolicy = .storeOriginalData
        }
    }

    func storeAvatar(data: Data, image: UIImage, space: String?, device: String, id: String) {
        guard let reference = LeverMedia(space: space, device: device, kind: .avatar, id: id) else { return }
        pipeline.cache.storeCachedData(data, for: reference.originalRequest)
        pipeline.cache.storeCachedImage(
            ImageContainer(image: image),
            for: reference.request(maxPixels: AgentAvatarView.sharedPixelBucket),
            caches: [.memory]
        )
    }

    @discardableResult
    func storeAttachment(data: Data, space: String?, device: String, id: String) -> Bool {
        guard let reference = LeverMedia(space: space, device: device, kind: .attachment, id: id) else { return false }
        pipeline.cache.storeCachedData(data, for: reference.originalRequest)
        return true
    }

    func clear() async {
        pipeline.invalidate()
        pipeline.cache.removeAll()
        await disk?.flush()
    }
}
