declare module '@novnc/novnc' {
  export interface RFBCredentials {
    username?: string
    password?: string
    target?: string
  }

  export interface RFBOptions {
    shared?: boolean
    credentials?: RFBCredentials
    repeaterID?: string
    wsProtocols?: string[]
  }

  export default class RFB extends EventTarget {
    constructor(target: HTMLElement, urlOrChannel: string | WebSocket, options?: RFBOptions)
    viewOnly: boolean
    focusOnClick: boolean
    clipViewport: boolean
    dragViewport: boolean
    scaleViewport: boolean
    resizeSession: boolean
    showDotCursor: boolean
    background: string
    qualityLevel: number
    compressionLevel: number
    disconnect(): void
    focus(options?: FocusOptions): void
    blur(): void
    sendCredentials(credentials: RFBCredentials): void
    sendKey(keysym: number, code?: string | null, down?: boolean): void
    sendCtrlAltDel(): void
    clipboardPasteFrom(text: string): void
    machineShutdown(): void
    machineReboot(): void
    machineReset(): void
  }
}

declare module 'guacamole-common-js' {
  namespace Guacamole {
    class Status {
      code: number
      message?: string
    }

    class Tunnel {
      state: number
      onerror: ((status: Status) => void) | null
      onstatechange: ((state: number) => void) | null
      disconnect(): void
    }

    class WebSocketTunnel extends Tunnel {
      constructor(tunnelURL: string)
    }

    class InputStream {
      onblob: ((data: string) => void) | null
      onend: (() => void) | null
    }

    class OutputStream {
      sendBlob(data: string): void
      sendEnd(): void
    }

    class StringReader {
      constructor(stream: InputStream)
      ontext: ((text: string) => void) | null
      onend: (() => void) | null
    }

    class StringWriter {
      constructor(stream: OutputStream)
      sendText(text: string): void
      sendEnd(): void
    }

    class Display {
      getElement(): HTMLElement
      getWidth(): number
      getHeight(): number
      getScale(): number
      scale(scale: number): void
      getDefaultLayer(): { getCanvas(): HTMLCanvasElement }
      onresize: ((width: number, height: number) => void) | null
    }

    class Mouse {
      constructor(element: HTMLElement)
      currentState: Mouse.State
      onmousedown: ((state: Mouse.State) => void) | null
      onmouseup: ((state: Mouse.State) => void) | null
      onmousemove: ((state: Mouse.State) => void) | null
      onmouseout: (() => void) | null
    }

    namespace Mouse {
      class State {
        constructor(x?: number, y?: number, left?: boolean, middle?: boolean, right?: boolean, up?: boolean, down?: boolean)
        x: number
        y: number
        left: boolean
        middle: boolean
        right: boolean
        up: boolean
        down: boolean
      }
    }

    class Keyboard {
      constructor(element: HTMLElement | Document)
      onkeydown: ((keysym: number) => boolean | void) | null
      onkeyup: ((keysym: number) => void) | null
      reset(): void
    }

    class AudioPlayer {
      static getInstance(stream: InputStream, mimetype: string): AudioPlayer | null
    }

    class Client {
      constructor(tunnel: Tunnel)
      connect(data?: string): void
      disconnect(): void
      getDisplay(): Display
      sendKeyEvent(pressed: number, keysym: number): void
      sendMouseState(mouseState: Mouse.State, applyDisplayScale?: boolean): void
      sendSize(width: number, height: number): void
      createClipboardStream(mimetype: string, name?: string): OutputStream
      onstatechange: ((state: number) => void) | null
      onerror: ((status: Status) => void) | null
      onclipboard: ((stream: InputStream, mimetype: string) => void) | null
      onaudio: ((stream: InputStream, mimetype: string) => AudioPlayer | null) | null
    }
  }

  export default Guacamole
}
