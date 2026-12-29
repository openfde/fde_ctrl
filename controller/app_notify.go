package controller

import (
	"encoding/json"
	"fde_ctrl/logger"
	"fde_ctrl/response"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/godbus/dbus/v5"
)

type AppNotify struct {
	conn       *dbus.Conn
	path       dbus.ObjectPath
	iface      string
	signalName string
	dbusChanl  chan string
}

func (impl AppNotify) Setup(r *gin.RouterGroup) {
	v1 := r.Group("/v1")
	v1.POST("/app_notify", impl.NotifyHandler)
}

type AppNotifyRequestSimple struct {
	PackageName string
	OpCode      string
	Version     string
}

type AppNotifyRequest struct {
	AppNotifyRequestSimple
	Status        string
	FailedMessage string
}

func (impl AppNotify) NotifyHandler(c *gin.Context) {
	var request AppNotifyRequest
	err := c.ShouldBindJSON(&request)
	if err != nil {
		response.ResponseParamterError(c, err)
		return
	}
	if len(request.PackageName) == 0 || len(request.OpCode) == 0 {
		logger.Error("invalid_app_notify_request", "packagename or opcoe is empty", nil)
		response.Response(c, nil)
		return
	}
	// An install/uninstall notification is also a rescan hint: the software
	// center knows a package just changed, inotify covers everyone else.
	requestAppRescan()
	if len(request.Status) == 0 {
		var simpleRequest AppNotifyRequestSimple
		simpleRequest = AppNotifyRequestSimple{
			PackageName: request.PackageName,
			OpCode:      request.OpCode,
			Version:     request.Version,
		}
		err = impl.SendDbusMessage(simpleRequest)
	} else {
		err = impl.SendDbusMessage(request)
	}
	if err != nil {
		logger.Error("send_dbus_message", nil, err)
		response.ResponseError(c, http.StatusBadRequest, err)
		return
	}
	response.Response(c, nil)
}

func (d *AppNotify) Init() error {
	var err error
	d.conn, err = dbus.ConnectSessionBus()
	if err != nil {
		logger.Error("connect_session_bus", nil, err)
		return err
	}
	d.dbusChanl = make(chan string, 20)
	d.iface = "com.openfde.NotifyIf"
	d.path = dbus.ObjectPath("/com/openfde/Notify")
	d.signalName = "appStateNotify"
	go d.startDbusMessageWorker()
	return nil
}

func (d *AppNotify) SendDbusMessage(req interface{}) error {
	requests, err := json.Marshal(req)
	if err != nil {
		logger.Error("marshal_app_notify_request", nil, err)
		return err
	}

	d.dbusChanl <- string(requests)
	return nil
}

func (d *AppNotify) startDbusMessageWorker() {
	for {
		select {
		case msg := <-d.dbusChanl:
			logger.Info("dbus worker received", msg)
			sig := &dbus.Signal{
				Sender: ":1.0",
				Path:   d.path,
				Name:   d.iface + "." + d.signalName,
				Body:   []interface{}{msg},
			}
			d.conn.Emit(sig.Path, sig.Name, sig.Body...)
		}
	}
}
