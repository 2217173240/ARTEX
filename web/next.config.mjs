import { execSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const appVersion = String(JSON.parse(readFileSync(new URL("./package.json", import.meta.url), "utf8")).version ?? "");

// 静态导出：`NEXT_EXPORT=1 next build` 产出纯静态目录到 web/out，可直接丢进
// nginx web 根目录运行。开发(next dev)不设该变量，保留 /api 反代与热更新。
const isExport = process.env.NEXT_EXPORT === "1";
// Vercel demo：整站走 mock，无后端，无需 /api 反代。
const isMock = process.env.NEXT_PUBLIC_MOCK === "1";

// gitCommitBuildId 取当前提交的短哈希作为 BUILD_ID。cwd 必须显式指定为仓库根：
// next build 的工作目录可能是 web/，也可能被构建脚本改到别处。源码包没有 .git 时
// 回退到固定值 "artex"，保证构建仍可复现。
function gitCommitBuildId() {
  try {
    return execSync("git rev-parse --short HEAD", {
      cwd: fileURLToPath(new URL("..", import.meta.url)),
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
    }).trim();
  } catch {
    return "artex";
  }
}

/** @type {import('next').NextConfig} */
const nextConfig = {
  // 显式内联 NEXT_PUBLIC_MOCK 为编译期常量（"1" 或 "0"），确保未设置该环境变量的
  // 生产静态导出（release.yml / build.sh / 本地 build:static）能由 Turbopack 常量折叠裁剪 mock/ chunk。
  env: {
    NEXT_PUBLIC_MOCK: isMock ? "1" : "0",
    NEXT_PUBLIC_APP_VERSION: appVersion,
  },
  // 避免父目录的 lockfile 影响根目录推断及资源路径生成。
  turbopack: { root: fileURLToPath(new URL(".", import.meta.url)) },
  reactCompiler: true,
  // 可复现构建：Next 默认每次 build 随机生成 BUILD_ID，并写进 index.html 与 RSC payload
  // 等 300+ 个产物，导致同一提交两次构建的产物不一致。固定为当前提交的短哈希后，同一
  // 提交重复构建逐字节一致；可用 ARTEX_BUILD_ID 显式覆盖，无 .git 时回退 "artex"。
  generateBuildId: async () => process.env.ARTEX_BUILD_ID || gitCommitBuildId(),
  // 允许从局域网 IP 访问 dev 资源（HMR），按需增删。
  // dev 阶段放开任意 IPv4 来源访问 /_next/* 与 HMR（局域网 IP 变动也不受影响）。
  // 注意：Next 出于安全禁止裸 "*"，需用分段通配；"*.*.*.*" 匹配任意 IPv4。
  allowedDevOrigins: ["*.*.*.*"],
  compiler: {
    removeConsole: process.env.NODE_ENV === "production",
  },
  ...(isExport
    ? {
        // 纯静态导出：无 Node 运行时；图片不经优化；每个路由产出 <route>/index.html。
        output: "export",
        images: { unoptimized: true },
        trailingSlash: true,
      }
    : isMock
      ? {
          // Vercel mock demo：无后端，不需要 /api 反代。
          images: { unoptimized: true },
        }
      : {
          // 开发：把 /api/* 反代到 Go 后端（默认 :8787，可用 AUTOPENTEST_API 覆盖）。
          async rewrites() {
            const backend = process.env.AUTOPENTEST_API ?? "http://localhost:8787";
            return [{ source: "/api/:path*", destination: `${backend}/api/:path*` }];
          },
        }),
};

export default nextConfig;
