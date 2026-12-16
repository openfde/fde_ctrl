package controller

import (
	"strings"
	"testing"
)

func TestApps_Scan(t *testing.T) {
	type args struct {
		iconsPixmapsPath string
		desktopEntryPath string
	}
	tests := []struct {
		name    string
		impls   Apps
		args    args
		output  Apps
		wantErr bool
	}{
		{
			name: "ok",
			args: args{
				iconsPixmapsPath: "./test/pixmaps",
				desktopEntryPath: "./test/applications",
			},
			impls: Apps{},
			output: Apps{
				{
					Type:     "Application",
					Path:     "/usr/share/code/code --unity-launch %F",
					Icon:     "",
					IconPath: "test/pixmaps/vscode.png",
					IconType: ".png",
					Name:     "Visual Studio Code",
					ZhName:   "VS 开发",
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("FDE_ICON_ROOTS", "./test/icons")
			t.Setenv("FDE_ICON_SIZE", "64")
			t.Setenv("FDE_ICON_SCALE", "1")
			tt.impls.scan([]string{tt.args.iconsPixmapsPath}, tt.args.desktopEntryPath, false)

			foundCode, foundFonts := false, false
			for _, value := range tt.impls {
				if value.Name == "Visual Studio Code" {
					foundCode = true
					if value.IconType != tt.output[0].IconType {
						t.Errorf("Apps.AppScan() IconType %s output Icontype %s ", value.IconType, tt.output[0].IconType)
					}
					if value.IconPath != tt.output[0].IconPath {
						t.Errorf("Apps.AppScan() IconPath %s output IconPath %s ", value.IconPath, tt.output[0].IconPath)
					}
					if value.Path != tt.output[0].Path {
						t.Errorf("Apps.AppScan() path %s output path %s ", value.Path, tt.output[0].Path)
					}
					if value.ZhName != tt.output[0].ZhName {
						t.Errorf("Apps.AppScan() zhname %s output zhname %s ", value.ZhName, tt.output[0].ZhName)
					}
				}
				if value.Name == "Fonts" {
					foundFonts = true
					if value.IconType != ".png" {
						t.Errorf("Apps.AppScan() Fonts IconType %s want .png", value.IconType)
					}
					if !strings.Contains(value.IconPath, "ukui-icon-theme-default") {
						t.Errorf("Apps.AppScan() Fonts IconPath %s want theme icon", value.IconPath)
					}
				}
			}
			if !foundCode || !foundFonts {
				t.Errorf("Apps.AppScan() foundCode %v foundFonts %v", foundCode, foundFonts)
			}
		})
	}
}

func Test_validatePage(t *testing.T) {
	type args struct {
		start  int
		end    int
		length int
	}
	tests := []struct {
		name  string
		args  args
		want  int
		want1 int
	}{
		{
			name: "start great than length",
			args: args{
				start:  10,
				length: 9,
			},
			want:  9,
			want1: 9,
		},
		{
			name: "end great than length",
			args: args{
				start:  1,
				length: 9,
				end:    12,
			},
			want:  1,
			want1: 9,
		},
		{
			name: "start great than end",
			args: args{
				start:  3,
				length: 9,
				end:    1,
			},
			want:  3,
			want1: 9,
		},
		{
			name: "normal",
			args: args{
				start:  0,
				length: 9,
				end:    5,
			},
			want:  0,
			want1: 5,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var src = [10]string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}
			got, got1 := validatePage(tt.args.start, tt.args.end, tt.args.length)
			if got != tt.want {
				t.Errorf("validatePage() got = %v, want %v", got, tt.want)
			}
			if got1 != tt.want1 {
				t.Errorf("validatePage() got1 = %v, want %v", got1, tt.want1)
			}
			t.Log(src[got:got1])
		})
	}
}
