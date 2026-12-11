import { toSvg } from "jdenticon";

// AVATAR_MAX_BYTES 上传头像的体积上限：与后端 user_avatars 的 CHECK 约束一致（256 KiB）
export const AVATAR_MAX_BYTES = 256 * 1024;
// AVATAR_MAX_EDGE 压缩后头像的最长边像素：头像展示最大 96px，256 足够 2x 屏清晰
export const AVATAR_MAX_EDGE = 256;

// AVATAR_QUALITIES 逐档下调的 JPEG 质量：先降质量再降边长，保证清晰度优先
const AVATAR_QUALITIES = [0.92, 0.8, 0.65, 0.5];
// AVATAR_EDGES 依次尝试的边长：256 仍超限时再降到 128 重新迭代
const AVATAR_EDGES = [AVATAR_MAX_EDGE, 128];

// identiconDataURL 用 unionID 作种子在本地生成 Identicon（data URL）。
//
// 图案只存在于前端渲染层：既不上传后端也不落库，保证「未上传头像」的用户
// 也有可辨识的默认头像，且不增加任何存储与带宽成本。
export function identiconDataURL(seed: string, size = 256): string {
  if (!seed) {
    return "";
  }
  return `data:image/svg+xml;utf8,${encodeURIComponent(toSvg(seed, size))}`;
}

// AvatarPrepareError 前端预处理失败的原因：invalid 表示无法解码为图片，
// too-large 表示压缩到最小档仍超过体积上限。调用方据此给出不同的本地提示。
export class AvatarPrepareError extends Error {
  readonly reason: "invalid" | "too-large";

  constructor(reason: "invalid" | "too-large") {
    super(reason);
    this.name = "AvatarPrepareError";
    this.reason = reason;
  }
}

// canvasToBlob 把 canvas 编码为 JPEG；toBlob 是回调式 API，此处包装为 Promise
function canvasToBlob(canvas: HTMLCanvasElement, quality: number): Promise<Blob | null> {
  return new Promise((resolve) => canvas.toBlob(resolve, "image/jpeg", quality));
}

// renderAvatar 把原图居中裁剪为正方形后绘制到 edge×edge 的 canvas 并编码为 JPEG
async function renderAvatar(image: HTMLImageElement, edge: number, quality: number): Promise<Blob> {
  const canvas = document.createElement("canvas");
  canvas.width = edge;
  canvas.height = edge;
  const ctx = canvas.getContext("2d");
  if (ctx === null) {
    throw new AvatarPrepareError("invalid");
  }
  // 先铺白底：JPEG 没有透明通道，原图透明区域若直接绘制会变成黑块
  ctx.fillStyle = "#ffffff";
  ctx.fillRect(0, 0, edge, edge);
  // 以短边为边长取中心区域，避免拉伸变形
  const side = Math.min(image.naturalWidth, image.naturalHeight);
  ctx.drawImage(
    image,
    (image.naturalWidth - side) / 2,
    (image.naturalHeight - side) / 2,
    side,
    side,
    0,
    0,
    edge,
    edge,
  );
  const blob = await canvasToBlob(canvas, quality);
  if (blob === null) {
    throw new AvatarPrepareError("invalid");
  }
  return blob;
}

// prepareAvatarFile 把用户选中的图片预处理为「居中裁剪正方形 + 边长 ≤ 256 + ≤ 256 KiB」的 JPEG。
// 失败抛 AvatarPrepareError，调用方据此在本地提示，不发起上传请求。
export async function prepareAvatarFile(file: File): Promise<Blob> {
  const url = URL.createObjectURL(file);
  try {
    const image = new Image();
    image.src = url;
    await image.decode();
    for (const edge of AVATAR_EDGES) {
      for (const quality of AVATAR_QUALITIES) {
        const blob = await renderAvatar(image, edge, quality);
        if (blob.size <= AVATAR_MAX_BYTES) {
          return blob;
        }
      }
    }
    throw new AvatarPrepareError("too-large");
  } catch (err: unknown) {
    if (err instanceof AvatarPrepareError) {
      throw err;
    }
    // decode / drawImage 抛错说明浏览器无法读取该文件（非图片、格式不支持、文件损坏）
    throw new AvatarPrepareError("invalid");
  } finally {
    URL.revokeObjectURL(url);
  }
}
