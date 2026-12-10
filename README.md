# HqHelper Client
[![GitHub Release](https://img.shields.io/github/v/release/InfSein/hqhelper-client?style=flat&logo=github)](https://github.com/InfSein/hqhelper-client/releases) [![GitHub Downloads (all assets, all releases)](https://img.shields.io/github/downloads/InfSein/hqhelper-client/total?style=flat&logo=github)](https://github.com/InfSein/hqhelper-client/releases) <br>
![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white) ![MyGo](https://img.shields.io/badge/MyGo-1.0.0--beta.10-blue) ![Node.js](https://img.shields.io/badge/Node.js-22+-339933?logo=node.js&logoColor=white)

The MyGo client designed for [HqHelper](https://github.com/InfSein/hqhelper-dawntrail) .

## Use client

Download in [Download Page](https://download.hqhelper.com),

Or in [Latest Release](https://github.com/InfSein/hqhelper-client/releases).

## Build Guideline

### Pull and Install

Requires **Go 1.27+** and **Node.js 22+**.

```bash
git clone https://github.com/InfSein/hqhelper-client.git
cd hqhelper-client
git submodule update --init --recursive
cd hqhelper
npm i
cd ..
npm run hqhelper-build
```

### Dev and build

> [!TIP]\
> Run after `Pull and Install` .

- **Dev**: `npm run client-dev`
- **Build (current platform)**: `npm run client-build`
- **Build (specific platforms)**: `npm run client-build -- --win --mac --linux`
