/** @type {import('tailwindcss').Config} */
export default {
  content: ['./index.html', './src/**/*.{ts,tsx}'],
  theme: {
    extend: {
      fontFamily: {
        sans: ['Inter', 'Segoe UI', 'PingFang SC', 'Microsoft YaHei', 'system-ui', 'sans-serif'],
        mono: ['JetBrains Mono', 'Cascadia Code', 'Consolas', 'monospace'],
      },
      colors: {
        g: {
          bg: '#000000',
          surface: 'rgba(255, 255, 255, 0.05)',
          surface2: 'rgba(255, 255, 255, 0.10)',
          surface3: 'rgba(255, 255, 255, 0.16)',
          border: 'rgba(255, 255, 255, 0.10)',
          text: '#EDEDED',
          muted: '#999999',
          dim: '#666666',
          accent: '#FFFFFF',
          accent2: '#D9D9D9',
          onAccent: '#000000',
          green: '#86EFAC',
          amber: '#FDE68A',
          red: '#FCA5A5',
        },
      },
    },
  },
  plugins: [],
}
