package main

import (
	"archive/zip"
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/bypass/ApkCheckPack/pkg/anti"
	"github.com/bypass/ApkCheckPack/pkg/certificate"
	"github.com/bypass/ApkCheckPack/pkg/hardcode"
	"github.com/bypass/ApkCheckPack/pkg/pack"
	"github.com/bypass/ApkCheckPack/pkg/sdk"
)

// 命令行参数
var (
	argFilePath   = flag.String("f", "", "指定APK/AAR文件路径或目录")
	argCheckRoot  = flag.Bool("root", true, "是否检测ROOT特征")
	argCheckEmu   = flag.Bool("emu", true, "是否检测模拟器特征")
	argCheckDebug = flag.Bool("debug", true, "是否检测反调试特征")
	argCheckProxy = flag.Bool("proxy", true, "是否检测代理特征")
	argCheckSDK   = flag.Bool("sdk", true, "是否检测第三方SDK")
	argCheckHard  = flag.Bool("hardcode", false, "是否检测硬编码信息")
	argCheckCert  = flag.Bool("cert", true, "是否检测证书信息")
	argMaxSize    = flag.Int64("maxsize", 500, "单个文件最大扫描大小(MB)")
	argRecursive  = flag.Bool("r", true, "是否递归扫描内嵌APK")
)

func printUsage() {
	fmt.Println("APK/AAR检测工具 - 用于检测APK和AAR文件中的特征")
	fmt.Println("\n用法:")
	fmt.Println("  ApkCheckPack [参数] -f <APK或AAR文件路径>")
	fmt.Println("\n检测类型:")
	fmt.Println("  -root      启用ROOT检测 (默认: 开启)")
	fmt.Println("  -emu       启用模拟器检测 (默认: 开启)")
	fmt.Println("  -debug     启用反调试检测 (默认: 开启)")
	fmt.Println("  -proxy     启用代理检测 (默认: 开启)")
	fmt.Println("  -sdk       启用第三方SDK检测 (默认: 开启)")
	fmt.Println("  -hardcode  启用硬编码检测 (默认: 关闭)")
	fmt.Println("  -cert      启用证书检测 (默认: 开启)")
	fmt.Println("\n扫描控制:")
	fmt.Println("  -maxsize   单个文件最大扫描大小(MB) (默认: 500)")
	fmt.Println("  -r         递归扫描内嵌APK (默认: 开启)")
	fmt.Println("\n示例:")
	fmt.Println("  ApkCheckPack -f test.apk")
	fmt.Println("  ApkCheckPack -f test.aar -cert=false")
	fmt.Println("  ApkCheckPack -f ./sdks -r=false -maxsize 100")
}

func main() {
	flag.Usage = printUsage
	helpFlag := flag.Bool("help", false, "显示帮助信息")
	flag.Parse()

	if *helpFlag || len(os.Args) < 2 {
		printUsage()
		return
	}

	if *argFilePath == "" {
		fmt.Println("错误: 必须提供APK/AAR文件路径或文件夹路径")
		fmt.Println("使用 -help 查看帮助信息")
		return
	}

	fmt.Println("APK/AAR检测工具 - 扫描配置:")
	fmt.Printf("- 文件路径: %s\n", *argFilePath)
	fmt.Printf("- 检测类型: ROOT(%v) 模拟器(%v) 反调试(%v) 代理(%v) SDK(%v) 硬编码(%v) 证书(%v)\n",
		*argCheckRoot, *argCheckEmu, *argCheckDebug, *argCheckProxy, *argCheckSDK, *argCheckHard, *argCheckCert)
	fmt.Printf("- 最大文件大小: %d MB\n", *argMaxSize)
	fmt.Printf("- 递归扫描: %v\n", *argRecursive)
	fmt.Println("---------------------------------------------------")

	info, err := os.Stat(*argFilePath)
	if err != nil {
		fmt.Printf("错误: 无效的路径：%s\n", *argFilePath)
		return
	}

	if info.IsDir() {
		if err := scanAPKFolder(*argFilePath); err != nil {
			fmt.Printf("扫描文件夹 %s 失败：%v\n", *argFilePath, err)
		}
	} else {
		if err := scanAPKFile(*argFilePath); err != nil {
			fmt.Printf("扫描文件 %s 失败：%v\n", *argFilePath, err)
		}
	}
}

func scanAPKFolder(folderPath string) error {
	fileList := []string{}

	err := filepath.Walk(folderPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		lowerPath := strings.ToLower(path)
		if !info.IsDir() && (strings.HasSuffix(lowerPath, ".apk") || strings.HasSuffix(lowerPath, ".aar")) {
			fileList = append(fileList, path)
		}
		return nil
	})
	if err != nil {
		return err
	}

	for _, filePath := range fileList {
		if err := scanAPKFile(filePath); err != nil {
			fmt.Printf("扫描文件 %s 失败：%v\n", filePath, err)
		}
	}
	return nil
}

func scanAPKFile(filePath string) error {
	targetPath := filePath

	// 如果是 .aar 文件，自动转换为临时 .apk
	if strings.HasSuffix(strings.ToLower(filePath), ".aar") {
		fmt.Printf("[*] 检测到AAR文件，正在自动构建临时环境: %s\n", filePath)
		tempApk, cleanup, err := convertAarToTempApk(filePath)
		if err != nil {
			fmt.Printf("转换AAR文件 %s 失败: %v\n", filePath, err)
			return err
		}
		defer cleanup()
		targetPath = tempApk
	}

	apkReader, err := zip.OpenReader(targetPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return nil
	}
	defer apkReader.Close()

	fmt.Printf("正在扫描文件: %s\n", filePath)
	scanAPKData(&apkReader.Reader, false)

	// 如果启用递归扫描，扫描内嵌APK
	if *argRecursive {
		scanEmbeddedAPKs(&apkReader.Reader)
	}
	return nil
}

// 计算适当的文件大小限制
func calculateSizeLimit(fileSize int64) int64 {
	maxLimit := int64(1024 * 1024 * (*argMaxSize))
	if fileSize > 0 && fileSize < maxLimit {
		return fileSize
	}
	return maxLimit
}

// 扫描内嵌的APK文件
func scanEmbeddedAPKs(apkReader *zip.Reader) {
	for _, file := range apkReader.File {
		if path.Ext(file.Name) != ".apk" {
			continue
		}

		fmt.Printf("\n  - [!]内嵌APK文件: %s\n", file.Name)

		fileReader, err := file.Open()
		if err != nil {
			fmt.Printf("    - 打开内嵌APK失败: %v\n", err)
			continue
		}

		fileSize := int64(file.UncompressedSize64)
		sizeLimit := calculateSizeLimit(fileSize)

		var embeddedReader *zip.Reader
		if sizeLimit > int64(*argMaxSize)*1024*1024 {
			tempFile, err := os.CreateTemp("", "embedded_apk_*.apk")
			if err != nil {
				fmt.Printf("    - 创建临时文件失败: %v\n", err)
				fileReader.Close()
				continue
			}
			tempFileName := tempFile.Name()
			_, _ = io.Copy(tempFile, io.LimitReader(fileReader, sizeLimit))
			tempFile.Close()
			fileReader.Close()

			defer os.Remove(tempFileName)
			tempFile2, err := os.Open(tempFileName)
			if err != nil {
				fmt.Printf("    - 重新打开临时文件失败: %v\n", err)
				continue
			}
			tempInfo, _ := tempFile2.Stat()
			embeddedReader, err = zip.NewReader(tempFile2, tempInfo.Size())
			tempFile2.Close()
			if err != nil {
				fmt.Printf("    - 解析内嵌APK失败: %v\n", err)
				continue
			}
		} else {
			data, err := io.ReadAll(io.LimitReader(fileReader, sizeLimit))
			fileReader.Close()
			if err != nil {
				fmt.Printf("    - 读取内嵌APK内容失败: %v\n", err)
				continue
			}
			embeddedReader, err = zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				fmt.Printf("    - 解析内嵌APK失败: %v\n", err)
				continue
			}
		}

		if fileSize > 0 {
			fmt.Printf("    - 内嵌APK大小: %.2f MB\n", float64(fileSize)/(1024*1024))
		}

		scanAPKData(embeddedReader, true)
	}
}

// 执行APK数据扫描
func scanAPKData(apkReader *zip.Reader, isEmbedded bool) error {
	maxScanBytes := int64(*argMaxSize) * 1024 * 1024

	// 检测加固特征
	pack.Detect(apkReader, isEmbedded, maxScanBytes)

	// 根据参数控制安全检测
	if *argCheckRoot || *argCheckEmu || *argCheckDebug || *argCheckProxy {
		antiOpts := anti.Options{
			CheckRoot:   *argCheckRoot,
			CheckEmu:    *argCheckEmu,
			CheckDebug:  *argCheckDebug,
			CheckProxy:  *argCheckProxy,
			MaxScanSize: maxScanBytes,
		}
		anti.Detect(apkReader, antiOpts, isEmbedded)
	}

	// 执行SDK检测
	if *argCheckSDK {
		sdk.Detect(apkReader, isEmbedded)
	}

	// 根据参数控制证书检测
	if *argCheckCert {
		certificate.Detect(apkReader, isEmbedded)
	}

	// 根据参数控制硬编码检测
	if *argCheckHard {
		hardcode.Detect(apkReader, maxScanBytes)
	}

	fmt.Printf("\n")
	return nil
}

// findD8AndJava 跨平台自动寻找可用的 d8 和高版本 JAVA_HOME
func findD8AndJava() (string, string, bool) {
	homeDir, _ := os.UserHomeDir()
	d8Name := "d8"
	if runtime.GOOS == "windows" {
		d8Name = "d8.bat"
	}

	// 1. 优先从系统环境变量 PATH 中查找
	if pathD8, err := exec.LookPath(d8Name); err == nil {
		return pathD8, "", true
	}

	// 2. 根据操作系统去默认安装路径查找
	var sdkGlob, jbrPath string
	switch runtime.GOOS {
	case "windows":
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			localAppData = filepath.Join(homeDir, "AppData", "Local")
		}
		sdkGlob = filepath.Join(localAppData, "Android", "Sdk", "build-tools", "*", "d8.bat")
		jbrPath = `C:\Program Files\Android\Android Studio\jbr`
	case "darwin": // macOS
		sdkGlob = filepath.Join(homeDir, "Library", "Android", "sdk", "build-tools", "*", "d8")
		jbrPath = "/Applications/Android Studio.app/Contents/jbr/Contents/Home"
	default: // Linux
		sdkGlob = filepath.Join(homeDir, "Android", "Sdk", "build-tools", "*", "d8")
		jbrPath = "/opt/android-studio/jbr"
	}

	d8Path := ""
	if matches, _ := filepath.Glob(sdkGlob); len(matches) > 0 {
		d8Path = matches[len(matches)-1] // 取版本号最新的一个
	}

	javaHome := ""
	if _, err := os.Stat(jbrPath); err == nil {
		javaHome = jbrPath
	}

	return d8Path, javaHome, d8Path != ""
}

// convertAarToTempApk 将 .aar 转换为临时 .apk 文件，返回临时文件路径和清理函数
func convertAarToTempApk(aarPath string) (string, func(), error) {
	tempDir, err := os.MkdirTemp("", "apkcheck_aar_*")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { os.RemoveAll(tempDir) }

	// 1. 解压 AAR 到临时目录
	r, err := zip.OpenReader(aarPath)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	defer r.Close()

	hasJar := false
	for _, f := range r.File {
		name := f.Name
		// 将 AAR 的 jni/ 目录映射为 APK 的 lib/ 目录
		if strings.HasPrefix(name, "jni/") {
			name = "lib/" + strings.TrimPrefix(name, "jni/")
		}
		destPath := filepath.Join(tempDir, name)
		if f.FileInfo().IsDir() {
			os.MkdirAll(destPath, os.ModePerm)
			continue
		}
		os.MkdirAll(filepath.Dir(destPath), os.ModePerm)
		outFile, err := os.OpenFile(destPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, f.Mode())
		if err != nil {
			continue
		}
		rc, err := f.Open()
		if err == nil {
			io.Copy(outFile, rc)
			rc.Close()
		}
		outFile.Close()
		if f.Name == "classes.jar" {
			hasJar = true
		}
	}

	// 2. 尝试转换 classes.jar -> classes.dex
	if hasJar {
		jarPath := filepath.Join(tempDir, "classes.jar")
		d8Path, javaHome, found := findD8AndJava()
		if !found {
			fmt.Println("  [提示] 当前环境未检测到 Android SDK (d8)，跳过 Java 字节码(classes.jar)转换，仅扫描 .so 库与资源特征。")
			fmt.Println("         如需完整检测 Java 层特征，请安装 Android Studio 或将 build-tools 目录加入系统 PATH 环境变量。")
		} else {
			cmd := exec.Command(d8Path, jarPath, "--output", tempDir)
			if javaHome != "" {
				cmd.Env = append(os.Environ(), "JAVA_HOME="+javaHome)
			}
			if out, err := cmd.CombinedOutput(); err != nil {
				fmt.Printf("  [警告] d8 转换 classes.jar 失败 (将仅扫描 .so 和资源): %v\n  %s\n", err, string(out))
			}
		}
		os.Remove(jarPath)
	}

	// 3. 重新打包为临时 .apk
	tempApkPath := filepath.Join(tempDir, filepath.Base(aarPath)+".apk")
	apkFile, err := os.Create(tempApkPath)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	defer apkFile.Close()

	zw := zip.NewWriter(apkFile)
	filepath.Walk(tempDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || path == tempApkPath {
			return nil
		}
		relPath, _ := filepath.Rel(tempDir, path)
		// 统一使用正斜杠 / 作为 zip 内部路径分隔符，确保 Windows 下生成的包结构标准
		relPath = filepath.ToSlash(relPath)
		w, err := zw.Create(relPath)
		if err != nil {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		io.Copy(w, f)
		return nil
	})
	zw.Close()

	return tempApkPath, cleanup, nil
}

