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
          bg: '#131314',
          surface: '#1E1F20',
          surface2: '#282A2C',
          border: '#2D2F31',
          text: '#E3E3E3',
          muted: '#9AA0A6',
          dim: '#6B6F72',
          accent: '#A8C7FA',
          accent2: '#8AB4F8',
          onAccent: '#062E6F',
          green: '#81C995',
          amber: '#FDD663',
          red: '#F28B82',
        },
      },
    },
  },
  plugins: [],
}
